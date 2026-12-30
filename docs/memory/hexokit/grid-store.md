---
type: memory
description: "Grid embedded SQLite workspace/tab/layout store (`internal/gridstore`) using pure-Go `modernc.org/sqlite` (WAL + `synchronous=FULL`) at `$XDG_STATE_HOME/grid/grid/state.db`, Schema v2 with `sole_writer=server` and durable `host_id` (`host_<ULID>`), exclusive `server.lock` writer lock, `OpenReadOnlyStore` (`mode=ro`), `EvaluateWriterPreflight`, fail-closed future/v1 schema guards, ACID transactions, independent `gmuxd` engine lifetimes, and `DaemonEngineStatus` reconciliation."
---
# Grid Store (`internal/gridstore`)

**Domain**: hexokit (Grid)

## Overview

`app/backend/internal/gridstore` implements Grid's durable embedded SQLite store (`state.db`, Constitution §II narrow carve-out) — the workspace authority for Grid workspaces, ordered tabs, split/stack layout trees, typed surfaces, Plan Machine bindings/issue links, and backing resources under `$XDG_STATE_HOME/grid/grid/`, joined at read time with live `shllai/gmux` (`gmuxd`) instances, read-only `manifest.json` fallback, ephemeral `/ws/grid/terminals` viewer registrations, and sharded Constitution §X agent-state sidecars (`261227-ccfm-grid-workspace-store-legacy-bridge`, `261229-c46h-grid-plan-machine-riff-operator`, SHL-139).

## On-Disk Layout

```text
$XDG_STATE_HOME/grid/
├── grid/
│   ├── server.lock                    # exclusive non-blocking OS flock + JSON owner metadata (0600)
│   ├── state.db                       # single embedded SQLite DB (0600 inside 0700 dir; WAL + FULL)
│   ├── state.db-wal                   # bounded SQLite write-ahead log
│   └── state.db-shm                   # SQLite WAL shared-memory index
├── mux/
│   └── <mux_id>/                      # per-workspace gmuxd state dir (gmux.sock, manifest.json, gmuxd.pid, gmuxd.meta.json)
└── agent-state/
    └── <mux_id>/<terminal_id>.json    # Constitution X ephemeral agent-hook telemetry sidecars (plain JSON)
```

Leaf directories resolve through `internal/apphome` (`GridDir()`, `MuxDir()`, `AgentStateDir()`).

## Embedded SQLite Engine & Schema

- **Driver & lifecycle (`sqlite.go`, `store.go`)**: Uses pure-Go `modernc.org/sqlite` (zero CGo, `database/sql` driver `"sqlite"`) so `CGO_ENABLED=0` builds remain intact. `NewStore(dir string)` is non-erroring; `OpenReadOnlyStore(dir string)` / `OpenDefaultReadOnlyStore()` open SQLite in read-only mode (`mode=ro`, zero directory/file creation, zero DDL/bootstrap writes) and fail every write transaction with `ErrReadOnlyStore`. `ensureOpen()` lazily creates `<dir>` (`0o700`), initializes `<dir>/state.db` (`0o600`), configures `SetMaxOpenConns(1)`, and checks `meta['schema_version']` before executing any DDL or `INSERT`. When `meta['schema_version'] > SchemaVersionCurrent` (`2`), `ensureOpen()` leaves `state.db` unmodified on disk, records `*IncompatibleSchemaError{Path, Found, Supported}` on `Store`, keeps read-only diagnostic queries (`ReadHost`, `ReadWorkspace`, `HostID`, `ListWorkspaceIDs`, `ReadMetaInfo`) operational, skips WAL truncation in `Close()`, and fails every `withImmediateTx` write path (including runtime checks inside the transaction) with `*IncompatibleSchemaError` (`261230-glez-headless-gridd-server-negotiation`). Otherwise `bootstrapSchema` creates tables with plain `CREATE TABLE IF NOT EXISTS` DDL (no ORM or migration framework), atomically upgrades `meta['schema_version']` from `'1'` to `'2'` (`SchemaVersion2 = 2`) and sets `meta['sole_writer'] = 'server'` (`SoleWriterServer`), and seeds `meta['host_id'] = NewHostID()` via `INSERT OR IGNORE`. Schema v2 is strictly additive over Schema v1 — preserving all tables, columns, and stable IDs (`host_*`, `ws_*`, `tab_*`, `stk_*`, `sfc_*`, `res_*`, `mux_id`) — while fencing out legacy Schema v1 writers fail-closed (`ver > SchemaVersion1` returns `*IncompatibleSchemaError` on every write whether the v2 server is running or stopped). `DBPath()` returns `<dir>/state.db`. `Store.Close()`, `Service.Close()`, and `api.Server.CloseGridService()` run `PRAGMA wal_checkpoint(TRUNCATE)` and close `*sql.DB` during server graceful shutdown. (`261230-0yts-server-sole-writer-scheduler`)
- **Connection PRAGMAs & locking**: Every opened SQLite connection sets via DSN:
  - `_busy_timeout=5000` (`PRAGMA busy_timeout=5000`)
  - `_journal_mode=WAL` (`PRAGMA journal_mode=WAL`)
  - `_synchronous=FULL` (`PRAGMA synchronous=FULL`)
  - `_foreign_keys=ON` (`PRAGMA foreign_keys=ON`)
  - `_pragma=wal_autocheckpoint(1000)` (`PRAGMA wal_autocheckpoint=1000`)
  - `_txlock=immediate` (`BEGIN IMMEDIATE` for write transactions; `ReadOnly` transactions use deferred WAL read snapshots)
- **Bounded WAL checkpointing & hot-path isolation**: In addition to `wal_autocheckpoint=1000`, `Store` runs `PRAGMA wal_checkpoint(PASSIVE)` every `64` committed writes and `PRAGMA wal_checkpoint(TRUNCATE)` on `Close()`. Both `internal/gmux` and the `/ws/grid/terminals` relay path (`api/gmux_*`) are 100% free of `gridstore`, `database/sql`, and `sqlite` imports or calls.
- **Relational schema (`state.db`)**:
  - `meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)` — stores `schema_version` (`2`), `sole_writer` (`server`), durable `host_id` (`host_<ULID>`, inserted once with `INSERT OR IGNORE` and exposed via `Store.HostID()` / `Service.HostID()`), and `legacy_imported` marker. (`261230-glez-headless-gridd-server-negotiation`, `261230-0yts-server-sole-writer-scheduler`)
  - `host (id INTEGER PRIMARY KEY CHECK (id = 1), schema_version INTEGER NOT NULL DEFAULT 1, rev INTEGER NOT NULL DEFAULT 0 CHECK (rev >= 0), updated_at TEXT NOT NULL, workspace_order_json TEXT NOT NULL)` — singleton host ordering and revision.
  - `workspaces (id TEXT PRIMARY KEY, slug TEXT NOT NULL UNIQUE, name TEXT NOT NULL, mux_id TEXT NOT NULL, schema_version INTEGER NOT NULL DEFAULT 1, rev INTEGER NOT NULL CHECK (rev >= 0), updated_at TEXT NOT NULL, plan_project_slug TEXT NOT NULL DEFAULT '', doc_json TEXT NOT NULL)` — indexed workspace columns (including partial index `idx_workspaces_plan_project` on `plan_project_slug WHERE plan_project_slug != ''`) with full `WorkspaceDoc` JSON.
  - `plan_issue_links (workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, tab_id TEXT NOT NULL, surface_id TEXT NOT NULL DEFAULT '', plan_issue_key TEXT NOT NULL, PRIMARY KEY (workspace_id, tab_id, surface_id))` — indexed on `(workspace_id, plan_issue_key)` (`idx_plan_issue_links_ws_key`), storing tab-level (`surface_id = ''`) and surface-level (`surface_id = sfc_<ulid>`) issue links synchronized atomically inside the same `BEGIN IMMEDIATE` transaction as `doc_json` across `CreateWorkspace`, `updateWorkspaceRowTx`, `MutateTwoWorkspaces`, and `importLegacyIntoDB`. `bootstrapSchema` inspects `PRAGMA table_info(workspaces)` and `sqlite_master` to idempotently add `plan_project_slug` and backfill both `plan_project_slug` and `plan_issue_links` from existing `doc_json` rows on pre-existing v1 `state.db` files before creating `idx_workspaces_plan_project`. (`261229-c46h-grid-plan-machine-riff-operator`)
  - `idempotency (seq INTEGER PRIMARY KEY AUTOINCREMENT, scope TEXT NOT NULL, workspace_id TEXT REFERENCES workspaces(id) ON DELETE CASCADE, op_id TEXT NOT NULL, digest TEXT NOT NULL, rev INTEGER NOT NULL, result_json TEXT NOT NULL, created_at TEXT NOT NULL, UNIQUE (scope, op_id), CHECK ((scope = 'host' AND workspace_id IS NULL) OR (scope = workspace_id)))` — indexed on `(scope, seq DESC)`.
  - `closed (workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, id TEXT NOT NULL, closed_at_ns INTEGER NOT NULL, kind TEXT NOT NULL CHECK (kind IN ('tab', 'surface')), entry_json TEXT NOT NULL, PRIMARY KEY (workspace_id, id))` — indexed on `(workspace_id, closed_at_ns DESC)`.

## Exclusive Server Writer Lock, Schema v2, and Migration Preflight

- **Exclusive Writer Lock (`lock.go`)**: `AcquireWriterLock(gridDir, WriterLockOwner) (*WriterLock, error)` takes a non-blocking exclusive OS flock (`filelock.TryExclusive` on `<gridDir>/server.lock`, mode `0600`) and atomically writes `WriterLockOwner` JSON (`lock_version: 1`, `pid`, `host_id`, `server_mode`, `version`, `bind_addr`, `started_at`) while holding the lock. On contention (`filelock.ErrBusy`), it reads the active owner metadata and returns `*WriterLockError{Path, Owner, Err: ErrWriterLockHeld}`. `UpdateOwner` refreshes owner metadata in place (e.g. `host_id` and actual `bind_addr`), `Release` clears owner metadata while still holding `LOCK_EX` before unlocking/closing without unlinking the inode, and `ProbeWriterLock(gridDir)` inspects `<gridDir>/server.lock` read-only via `probeLockFile` without creating directories or mutating state. (`261230-0yts-server-sole-writer-scheduler`)
- **Migration Preflight (`preflight.go`)**: `EvaluateWriterPreflight(ctx, WriterPreflightOptions) WriterPreflightReport` performs a side-effect-free inspection of `state.db` (via `OpenReadOnlyStore` + `ReadMetaInfo`), `server.lock` (`ProbeWriterLock`), local `GET /api/health` (`capabilities.soleWriter`), `cron/*.yaml` (scanning for deprecated `run: operator-loop` entries), and external `operator`/`cron` lock files held while `server.lock` is unheld. Closed-set types with `Parse*` and `//exhaustive:enforce`:
  - `WriterPreflightStatus` (`ParseWriterPreflightStatus`): `clean` | `upgrade_ready` | `obsolete_writers_detected` | `incompatible_schema`.
  - `ObsoleteWriterKind` (`ParseObsoleteWriterKind`): `obsolete_server` | `schema_v1_unmigrated` | `legacy_cron_operator_loop` | `foreign_state_lock` | `stale_lock_owner`.
  - `WriterPreflightReport` carries `{Status, SchemaVersion, SupportedSchemaVersion, SoleWriterActive, LockOwner, Findings: []ObsoleteWriterFinding{Kind, Target, Detail, Remedy}}` and backs `grid doctor [--json]` `"sole-writer preflight"`. (`261230-0yts-server-sole-writer-scheduler`)

## Schema v2, Prefixed ULIDs, and Closed-Set Enums

- **Identifiers (`id.go`)**: Monotonic millisecond Crockford Base32 26-char ULIDs (`crypto/rand` + per-ms carry) with entity prefixes `host_` (`Host`), `ws_` (`Workspace`), `tab_` (`Tab`), `stk_` (`Stack`), `sfc_` (`Surface`), `res_` (`Resource`), and `op_` (`PrefixOp` via `NewOpID()` for idempotent operations). Strict allowlists (`ValidateHostID`, `ValidateID`, `ValidateWorkspaceSlug`, `ValidateTag`, `ValidateOpID`, `ValidateClosedID`, plus `hexomux.ValidateMuxID`) reject `/`, `\`, `..`, NUL, and control characters before any query or subprocess call (Constitution §I). (`261230-glez-headless-gridd-server-negotiation`, `261230-419k-cli-host-api-routing`)
- **Closed-set enums (`types.go`, `idempotency.go`)**: Named Go string types with `String()` and `Parse*` functions enforced via `//exhaustive:enforce` switches:
  - `SurfaceKind`: `terminal | webview | vscode | gui`
  - `LayoutNodeType`: `split | stack`
  - `SplitDir`: `h | v`
  - `TerminalLiveState`: `live | exited | restorable | missing | daemon_unavailable | unattached`
  - `SurfaceLiveState`: `loading | ready | unreachable | blocked | code_server_unavailable | gui_unavailable`
  - `CloseMode`: `detach | terminate`
  - `StoreHealth`: `ok | corrupt`
  - `LayoutAction`: `focus_stack | select_surface | reorder_stack | set_split_weights`
  - `ClosedKind`: `tab | surface`
  - `OpLookupStatus`: `committed | in_flight | unknown` (`ParseOpLookupStatus`) (`261230-419k-cli-host-api-routing`)
  - `MuxSpawnMode`: `auto | systemd | launchd | direct`
  - `DaemonEngineStatus`: `running | not_started | engine_lost | unreachable`
- **Schema (`schema.go`)**: `HostDoc` indexes `workspace_order` and `workspaces` summaries (`id`, `slug`, `name`, `mux_id`). Each `WorkspaceDoc` stores workspace metadata (`default_cwd`, `agent_preset`, `operator_root`, `plan_project`, `ephemeral`, `protected`, `tag_styles`), `tab_order`, `tabs` (carrying `tags[]`, `color`, `marker`, `flair`, `note`, `role`, `owner`, `origin_group`, `agent_preset`, `plan_issue`, `operator_run`, `operator_workspace`, `legacy_window_id`, `focused_stack_id`, `layout`), `surfaces` (carrying optional `plan_issue`), and `resources` (`TerminalResource` with `mux_id`, `terminal_id`, `last_incarnation`, `spawn`, `legacy_pane_id`; `WebviewResource`; `VSCodeResource`; `GuiResource`). Empty workspaces (`tab_order: []`) and zero-terminal tabs are valid first-class states.

## Structural Invariants & Layout Tree Operations

- **Validation (`validate.go`)**: `ValidateHost` enforces schema version 1, non-negative `rev`, `workspace_order` ↔ `workspaces` bijection, valid IDs/slugs/`mux_id`s, and host-wide slug uniqueness. `ValidateWorkspace` enforces schema version 1, `tab_order` ↔ `tabs` bijection, 1:1 `Surface` → `Resource` binding (unattached `Resource` entries left by `CloseDetach` are permitted), 1:1 single-placement of every `surface_id` across all tabs, non-empty `StackNode.surface_ids` containing `active_surface_id`, `SplitNode` children `>= 2` with positive weights summing to `1.0` within `1e-6`, and valid `focused_stack_id` references.
- **Layout mutations (`layout.go`)**: `DFSStacks`, `DFSSurfaces`, `FindStack`, `FindSurfaceStack`, `NormalizeWeights`, `InsertIntoStack`, `SplitStack`, `DetachSurface` (prunes empty stacks, collapses single-child `SplitNode`s upward, repairs `focused_stack_id`), `MoveSurface` (intra-tab or cross-tab move in one workspace mutation; moving a sole surface onto its own stack is a no-op), `ReorderStackSurfaces`, `SetSplitWeights`, `SelectSurface`, and `FocusStack`. Stack insertion/move/attach `Index` fields use `*int` (`nil` appends; `0` inserts at front).

## Single-Transaction ACID Store, CAS, Idempotency & Undo Ring

- **Fresh reads & parameterized queries**: Every `ReadHost`, `ReadWorkspace`, `ListWorkspaceIDs`, `ResolveWorkspaceID`, `ListClosed`, `LoadClosed`, `CheckOpReplay`, and `LookupOp` reads `state.db` directly via parameterized `?` queries with zero authoritative in-memory document cache so external writers (`grid` CLI or concurrent `Store` instances) win immediately (Constitution §II). `LookupOp(opID, scope)` resolves optional `scope` (`"host"`, `ws_id`/slug, or `""` to return the newest matching entry across scopes) and returns `(IdempotencyEntry, bool, error)`; `RecordOp(scope, op, rev, resultJSON)` persists a committed idempotency entry inside `withImmediateTx` (idempotent on matching digest, `*IdempotencyConflictError` on mismatch). (`261230-419k-cli-host-api-routing`)
- **Atomic mutation pipeline (`store.go`, `idempotency.go`, `closed.go`)**:
  1. Open a `BEGIN IMMEDIATE` transaction (`busy_timeout=5000`).
  2. If `op_id != ""`, query `idempotency` for `(scope, op_id)` **before** CAS: matching SHA-256 request digest replays the stored `result_json` (`IdempotentReplay: true`); mismatched digest returns `*IdempotencyConflictError`.
  3. Verify `expected_rev == current.rev`, else return `*RevConflictError{ExpectedRev, CurrentRev, CurrentHost|CurrentWorkspace}`.
  4. Apply mutation, validate invariants (`ValidateHost` / `ValidateWorkspace`), increment `rev`, stamp UTC `updated_at`, and update tables with SQL-level CAS (`WHERE ... AND rev = ?`, verifying `RowsAffected() == 1`). Storage `UNIQUE(slug)` violations map to `ErrDuplicateSlug`.
  5. Insert into `idempotency` and prune that scope to the newest `IdempotencyRingCap = 128` rows by `seq`.
  6. Commit the SQLite transaction (any error triggers `Rollback()`).
- **Coordinated & multi-table transactions**:
  - `CreateWorkspace` and `DeleteWorkspace` update `workspaces`, `host`, and host `idempotency` in one transaction (`DeleteWorkspace` cascades workspace-scoped `idempotency` and `closed` rows via `ON DELETE CASCADE`).
  - `MutateWorkspaceWithHost` updates `workspaces`, enforces host-wide `UNIQUE(slug)`, and bumps `host` in one transaction.
  - `MutateWorkspaceWithClosed` commits `workspaces`, `idempotency`, and `closed` insert+prune (`ClosedRingCap = 10` per workspace, newest-first with nanosecond collision bumping) or `closed` deletion in one transaction.
  - `MutateTwoWorkspaces` atomically updates two `workspaces` rows (checking both `expected_rev` guards and validating both documents) and `idempotency` in one transaction.
- **Corrupt DB protection & WAL recovery**: Corrupt `state.db` files (`SQLITE_NOTADB`, `SQLITE_CORRUPT`, `SQLITE_FORMAT`) or malformed `doc_json`/`workspace_order_json`/invariants return `*CorruptError{Path: s.DBPath(), Err: err}` and never unlink, truncate, or overwrite `state.db`. Partial/truncated trailing uncommitted frames in `state.db-wal` recover cleanly to the last committed transaction on open.
- **First-open legacy JSON auto-import (`import_legacy.go`)**: When `<dir>/state.db` is absent, `ensureOpen()` checks `<dir>` for legacy `host.json`, `workspaces/*.json`, `idempotency/*.json`, and `closed/<ws_id>/*.json`. Authoritative legacy files (`host.json` and `workspaces/*.json`) are parsed and validated in memory first; corrupt authoritative JSON aborts with `*CorruptError` before creating `state.db`. When `workspaces/*.json` exist without `host.json`, `HostDoc` is synthesized from the sorted workspaces. Valid records are inserted into `state.db` in one transaction while leaving legacy files, `snapshots/`, and live `tmux` untouched; once `state.db` exists, subsequent opens read `state.db` exclusively.

## Lazy `gmuxd` Supervision, Live Reconciliation & Two-Phase Lifecycle

- **Lazy `MuxManager` & independent OS engine lifetimes (`daemon.go`)**: Resolves `<state>/mux/<mux_id>/gmux.sock` via `internal/gmux`. Empty workspaces and non-terminal-only tabs never start `gmuxd`. `EnsureRunning` checks socket health and otherwise spawns `gmuxd --state-dir <dir> --shards 2` (plus `--no-manifest` when `workspace.ephemeral == true`) under `<mux_id>.start.lock` using `exec.CommandContext` with explicit argv and writes `gmuxd.pid` alongside atomic `gmuxd.meta.json` (`ReadMuxPID`, `ReadMuxMeta`, `pid`, `mux_id`, `spawn_mode`, `unit`, `bin_path`, `started_at`) (`261230-1ihi-supervise-gridd-independent-engines`). Spawn modes (`MuxSpawnMode`, overridable via `GRID_MUX_SPAWN_MODE`, `SetSpawnMode`; `NewDefaultMuxManager()` defaults to `MuxSpawnAuto`, `NewMuxManager(muxDir, binPath)` defaults to `MuxSpawnDirect` for hermetic tests):
  - **Linux (`systemd` / `auto` when user manager reachable and not an isolated test rig)**: launches `systemd-run --user --no-block --unit=grid-mux-<mux_id>.service` (`SystemdMuxUnitName`) with `KillMode=process`, `CollectMode=inactive-or-failed`, `StandardOutput`/`StandardError` appending to `gmuxd.log`, and stripped `--setenv` passthrough, recording `MainPID` after HMXP `Ping`.
  - **macOS (`launchd` / `auto` when `gui/<uid>` reachable and not an isolated test rig)**: writes `<state>/launchd/mux/ai.shll.grid.mux.<mux_id>.plist` (`LaunchdMuxLabel`, never under `~/Library/LaunchAgents`) with `RunAtLoad: true`, `KeepAlive: false`, `AbandonProcessGroup: true`, and clean `EnvironmentVariables`, bootstraps into `gui/<uid>`, and records `pid` from `launchctl print`.
  - **Direct fallback (`direct`)**: detached `SysProcAttr{Setsid: true}` for containers, non-systemd/non-GUI hosts, and isolated test rigs.
  - **`Stop(muxID string) error`**: validates `muxID` (`gmux.ValidateMuxID`), reads `gmuxd.meta.json`, strictly validates `meta.Unit` against deterministic `SystemdMuxUnitName(muxID)` / `LaunchdMuxLabel(muxID)` (ignoring tampered/mismatched unit strings), stops the systemd unit (`systemctl --user stop` + `reset-failed`) or boots out + removes the transient launchd plist before falling back to `SIGTERM` → `SIGKILL` PID signaling, and cleans up `gmuxd.pid`, `gmuxd.meta.json`, and `gmux.sock` best-effort (`StopForTest` delegates to `Stop`). `DialExisting` dials without spawning.
- **Workspace deletion & E2E teardown hygiene (`service.go`, `scripts/test-e2e.sh`)**: `Service.DeleteWorkspace` captures candidate `mux_id`s (`doc.MuxID` plus each `TerminalResource.MuxID`) prior to deletion; after a non-replay delete succeeds, it closes live PTYs best-effort and invokes `sv.mux.Stop(muxID)` for each candidate `muxID` no longer referenced by any remaining workspace in `state.db` (`ws.MuxID` or `TerminalResource.MuxID`, failing safe on read errors). `scripts/test-e2e.sh` `cleanup()` runs `reap_gmuxd_under` across `$E2E_STATE_HOME` and all multi-rig `${RIG_STATE[*]}` directories before `rm -rf` so detached `gmuxd.pid` daemons never linger (`261228-vuei-grid-terminal-perf-webview-teardown`).
- **Agent-state sidecars (`agentstate.go`)**: `$XDG_STATE_HOME/grid/agent-state/<mux_id>/<terminal_id>.json` carries ephemeral Constitution §X telemetry (`mux_id`, `terminal_id`, `incarnation`, `pid`, `state`, `state_at`, `agent_session`, `agent_result`, `agent_turn`, `context_usage`, `step_start`, `updated_at`) as sharded per-terminal plain JSON files so 256 concurrent agent hooks never contend on `state.db`. Missing or corrupt sidecars degrade silently.
- **Live reconciliation (`reconcile.go`)**: `ReconcileHost`, `ReconcileWorkspace`, and exported read-only `ProbeMux` read `state.db` fresh (surfacing `store_state: "corrupt"` without mutating corrupt state; `ReconciledHostWorkspace` also carries `Protected`), inspect `gmuxd.pid`, `gmuxd.meta.json`, `gmux.sock`, and OS PID liveness (`PID`, `PIDAlive`, `SocketPresent`, `SpawnMode`, `Unit` on `DaemonHealth`) without spawning `gmuxd`, dial each referenced `mux_id` via `DialExisting` (`2s` dial / `3s` RPC timeouts), call `ListTerminals` and `DescribeTerminal` (`CapTerminalMetadata`), read agent sidecars and viewer summaries (`ViewerLookup` over `GmuxViewerRegistry`), and read `<state>/mux/<mux_id>/manifest.json` read-only when offline. Engine health classifies into `DaemonEngineStatus` (`running | not_started | engine_lost | unreachable`), distinguishing real engine loss (`gmuxd.pid` dead, stale refused socket, or disappeared engine with persisted terminal resources) from `not_started` or transient `unreachable`; terminals classify honestly into `live | exited | restorable | missing | daemon_unavailable`; unreferenced `gmuxd` terminals appear in `unattached_terminals` (`unattached`); detached resources appear in `detached_resources`; non-terminal surfaces classify into `ready | blocked | unreachable | code_server_unavailable | gui_unavailable`. `Service.Mux()` and `Service.AgentStateDir()` expose the underlying `*MuxManager` and agent-state sidecar directory override alongside `Service.Store()`. (`261230-1ihi`, `261230-419k-cli-host-api-routing`)
- **Two-phase lifecycle (`service.go`)**:
  - Terminal creation (`CreateTab`, `AddSurface`, `ReopenClosed`, missing `RespawnResource`) calls `Store.CheckOpReplay` before spawning, runs `EnsureRunning` + `CreateTerminal` + `SetLabels` (`workspace`, `resource`), then commits atomically; on CAS/commit failure or concurrent replay, newly created PTYs are closed best-effort.
  - `CloseDetach` removes `Surface`(s) from layout and `doc.Surfaces` while retaining the `Resource` unattached and keeping the PTY running; `CloseTerminate` atomically commits the removal, `idempotency`, and `closed` entry via `Store.MutateWorkspaceWithClosed`, then closes terminal PTYs best-effort on `gmuxd` (never stopping host `code-server` or `grid-gui`). `ReopenClosed` atomically restores the entry and deletes the `closed` row via `Store.MutateWorkspaceWithClosed`.
  - `RespawnResource` on `restorable`/`exited` calls `RespawnTerminal` preserving `terminal_id` and atomically committing `last_incarnation = incarnation+1`; `missing` recreates from `Spawn` and rebinds `terminal_id` + `last_incarnation`.

## Compatibility Bridges

- **URL target bridge (`resolve.go`)**: `ResolveTarget` and `ResolveTerminalOwner` emit canonical Grid paths `/workspace/{workspace_slug}/{tab_id}[#<surface_id>]` (aligned with `tabaddr.FormatCanonicalGridURL`, `xk tab url`, and frontend `lib/tab-ref.ts`) while resolving canonical `/workspace/{ws}/{tab_id}`, legacy `/grid/{ws}/{tab_id}`, 2-segment `/{ws}/{tab_id}`, and legacy numeric targets (`{N}`, `@{N}` via `tab.legacy_window_id`; `#%P` via `TerminalResource.legacy_pane_id`; `#web/<n>` and `#tty|terminal|code|vscode|web|webview|gui` in DFS order). (`261228-umbz-canonical-workspace-routes-url-classification`)
- **Presets (`presets.go`)**: `ResolveGridPreset` enforces 2-tier `Tab.agent_preset > Workspace.agent_preset` (`validate.ValidateAgentPresetName`); `ListPresetBindings` / `UpdatePresetBinding` back Settings preset rename/delete sweeps.
- **Plan Machine bindings, issue links & live inspection (`plan_links.go`)**: `Store` exposes `GetPlanProject`, `SetPlanProject` (validated via `validate.ValidatePlanID`, refusing `Protected` workspaces with `ErrProtected`), `ClearPlanProject`, `ListPlanBindings` (`workspace_slug -> plan_project_slug`), `ListWorkspaceSlugs`, `ListUserWorkspaceSlugs` (excluding protected workspaces), `GetOperatorRoot` (`OperatorRoot` falling back to `DefaultCwd`), `ListPlanIssueTabs` (joining `plan_issue_links` + `doc_json`, resolving primary terminal surface/`res_<ulid>`/`terminal_id`/`cwd`, and deduplicating `(tab_id, surface_id, issue_key)`), `SetTabPlanIssue` (validating `validate.ValidateIssueKey`), and `ClearTabPlanIssue` (targeting `tab_<ulid>` or `sfc_<ulid>`). `*Service` exposes `SnapshotWorkspacePanes` (`map[string]WorkspacePane` keyed by `sfc_<ulid>` with `Cwd`, `AgentState`, `PID`, `Dead`), `SnapshotHostPaneCwds`, and `CaptureTerminalTail` (non-fatal scrollback + initial `GridSnapshotMsg` via `hexomuxd`, degrading to `""` when offline). (`261229-c46h-grid-plan-machine-riff-operator`)
- **Operator bridge (`operator_bridge.go`)**: `SpawnOperatorTab` spawns operator terminals into Grid tabs stamped with `tags: [Group]`, `origin_group: Group`, `owner: "operator"`, `marker: "auto"`, `plan_issue`, and `note`, without dummy tmux sessions.
- **Read-only tmux import (`import_tmux.go`)**: `ImportTmuxSnapshot` translates a captured `snapshot.Snapshot` into a Grid `WorkspaceDoc`, preserving `legacy_window_id`/`legacy_pane_id`, session tags + `tag_styles`, and one-time `@rk_ses_agent_preset` propagation onto tabs lacking `@rk_win_agent_preset` without touching tmux or `snapshots/`.

## Requirements

### Requirement: Transactional Embedded SQLite Grid Store with CAS and Idempotency
`internal/gridstore` SHALL persist Grid state (`host`, `workspaces`, `idempotency`, `closed`) in `$XDG_STATE_HOME/grid/grid/state.db` (`modernc.org/sqlite`, WAL + `synchronous=FULL`, `foreign_keys=ON`, `busy_timeout=5000`) using fresh direct reads so external writes win, `op_id` idempotency verification before `expected_rev` CAS, corrupt-DB non-overwrite protection, and single-transaction `BEGIN IMMEDIATE` ACID commits (including `MutateWorkspaceWithClosed` and `MutateTwoWorkspaces`).

#### Scenario: Atomic Cross-Tab Move, Single-Tx Close/Reopen, and Conflict Handling
- **GIVEN** a workspace at `rev = 2` with a live terminal in Tab A and a webview in Tab B
- **WHEN** `MoveSurface` moves the terminal to Tab B
- **THEN** `rev` increments to `3` in one SQLite transaction, Tab A collapses single-child splits, and the live terminal keeps the identical `(mux_id, terminal_id, incarnation, shell_pid)`
- **AND WHEN** `CloseTab` (`CloseTerminate`) or `ReopenClosed` runs via `MutateWorkspaceWithClosed`, **THEN** `workspaces`, `idempotency`, and `closed` commit or roll back together in one transaction
- **AND WHEN** a stale write arrives with `expected_rev = 1`, **THEN** `*RevConflictError` rejects it with `state.db` untouched
- **AND WHEN** a committed `op_id` is retried with matching digest, **THEN** it replays without re-mutating or spawning duplicate terminals (and mismatched digests return `*IdempotencyConflictError`).

### Requirement: First-Open Legacy Plain-JSON Auto-Import
On first open when `<dir>/state.db` does not exist, `Store` SHALL import valid legacy `host.json`, `workspaces/*.json`, `idempotency/*.json`, and `closed/<ws_id>/*.json` into `state.db` in one transaction without modifying legacy files, `snapshots/`, or live `tmux`, aborting with `*CorruptError` before creating `state.db` if authoritative legacy JSON is corrupt.

#### Scenario: Non-Destructive Legacy Upgrade and Corrupt Legacy Guard
- **GIVEN** a grid directory containing legacy `host.json`, `workspaces/*.json`, `idempotency/*.json`, and `closed/<ws_id>/*.json` without `state.db`
- **WHEN** `Store` is opened for the first time
- **THEN** `state.db` is populated with identical revisions, workspace order, tabs, surfaces, resources, idempotency entries, and closed entries while legacy files remain unmodified on disk
- **AND WHEN** `Store` is reopened after subsequent SQLite mutations, **THEN** it reads `state.db` exclusively without re-importing.

### Requirement: Lazy `gmuxd` Supervision and Honest Reconciliation
`MuxManager` SHALL never start `gmuxd` for empty workspaces or non-terminal tabs, SHALL spawn per-workspace `gmuxd` detached (`Setsid: true`) on first terminal creation so terminals survive Go daemon restarts, and `ReconcileWorkspace` SHALL join live `gmuxd`, `manifest.json`, and agent sidecars into honest live states.

#### Scenario: `gmuxd` Restart Recovery (`manifest.json` → `restorable` → `respawn`)
- **GIVEN** a non-ephemeral workspace with a running terminal persisted to `manifest.json`
- **WHEN** `gmuxd` is killed and restarted on the same state directory
- **THEN** `ReconcileWorkspace` reports the terminal as `restorable` (never auto-launched) with saved `cwd`/`argv`
- **AND WHEN** `RespawnResource` runs, **THEN** `terminal_id` is preserved, `incarnation` increments by 1, `WorkspaceDoc.last_incarnation` updates atomically, and reconciliation reports `live`.

#### Scenario: Workspace Delete Stops Unreferenced `gmuxd` and Preserves Shared `mux_id`
- **GIVEN** Workspace A with a running `gmuxd` daemon (`gmuxd.pid` alive)
- **WHEN** `Service.DeleteWorkspace` deletes Workspace A (`force: true`) and no remaining workspace references that `mux_id`
- **THEN** `MuxManager.Stop(muxID)` terminates the `gmuxd` process and removes `gmux.sock` and `gmuxd.pid`
- **AND GIVEN** Workspace B still references that `mux_id` on a moved `TerminalResource.MuxID`, **WHEN** Workspace A is deleted, **THEN** that `gmuxd` daemon stays alive until Workspace B is also deleted.

### Requirement: Durable Host Identity, Exclusive Writer Lock, and Fail-Closed Schema Guard
`Store` SHALL persist a stable `host_<ULID>` identifier in `meta['host_id']` via `INSERT OR IGNORE` on first open (never overwritten across restarts or entrypoint switches between `gridd` and `grid serve`), upgrade `meta['schema_version']` to `'2'` (`SchemaVersionCurrent = 2`) with `meta['sole_writer'] = 'server'` on exclusive writer open while preserving all v1 IDs and plan bindings, refuse all writes fail-closed with `*IncompatibleSchemaError` when `meta['schema_version']` exceeds the caller's supported version, and refuse all writes with `ErrReadOnlyStore` on `OpenReadOnlyStore` (`mode=ro`). `AcquireWriterLock` SHALL reject concurrent server startups targeting the same `$XDG_STATE_HOME/grid/` with `*WriterLockError`, and `EvaluateWriterPreflight` SHALL report explicit structured findings for obsolete writers.

#### Scenario: Rolled-Back or Legacy Schema v1 Binary Refused Fail-Closed
- **GIVEN** a Schema v2 `state.db` carrying `meta['host_id'] = "host_01J..."`, `meta['schema_version'] = "2"`, and `meta['sole_writer'] = "server"`
- **WHEN** a `SchemaVersion1` `Store` opens it and attempts `CreateWorkspace`, `MutateHost`, `MutateWorkspace`, or `DeleteWorkspace` (whether the v2 server is running or stopped)
- **THEN** `HostID()` and `ReadHost()` succeed for diagnostics while every write returns `*IncompatibleSchemaError{Found: 2, Supported: 1}` and leaves `state.db` unchanged
- **AND WHEN** a read-only CLI command opens it via `OpenReadOnlyStore`, **THEN** reads succeed without touching `state.db` and any write returns `ErrReadOnlyStore`.

## Design Decisions

### Embedded Single-File SQLite (`modernc.org/sqlite`) with WAL + `synchronous=FULL`
**Decision**: Persist Grid metadata (`host`, `workspaces`, `idempotency`, `closed`) in a single local embedded SQLite file (`<state>/grid/state.db`) using pure-Go `modernc.org/sqlite` (zero CGo), `PRAGMA journal_mode=WAL`, `PRAGMA synchronous=FULL`, `PRAGMA foreign_keys=ON`, `PRAGMA busy_timeout=5000`, `SetMaxOpenConns(1)`, and `BEGIN IMMEDIATE` write transactions with periodic `PASSIVE` WAL checkpointing (every 64 writes) and `TRUNCATE` on `Close()`.
**Why**: Commits host index, workspace doc, idempotency ring, and closed-tab undo ring atomically in one ACID transaction, enforces `PRIMARY KEY`/`UNIQUE`/`FOREIGN KEY` invariants at the storage layer, enables atomic cross-workspace mutations (`MutateTwoWorkspaces`), and preserves `CGO_ENABLED=0` builds without a database server, ORM, or migration framework.
**Rejected**: Multi-file `flock` + `os.Rename` (cannot commit multiple tables/files atomically across crashes) or CGo `mattn/go-sqlite3` (breaks zero-CGo cross-compilation).
*Introduced by*: 261227-lty5-grid-store-embedded-sqlite

### Hybrid Relational Index + JSON Document Column (`workspaces.doc_json`)
**Decision**: Store normalized relational keys (`id`, `slug`, `name`, `mux_id`, `rev`, `updated_at`, `scope`, `op_id`, `closed_at_ns`, `kind`) as indexed SQLite columns with `PRIMARY KEY`/`UNIQUE`/`FOREIGN KEY` constraints while keeping full layout/surface/resource subtrees serialized in `workspaces.doc_json` (and `host.workspace_order_json`, `closed.entry_json`).
**Why**: Delivers storage-layer uniqueness, cascading deletes, and SQL-level revision CAS (`WHERE ... AND rev = ?`) without an ORM or a brittle multi-table schema for recursive `SplitNode`/`StackNode` layout trees.
**Rejected**: Fully normalized SQL tables for `tabs`/`stacks`/`splits`/`surfaces`/`resources` (heavy boilerplate for recursive trees with zero query benefit at ~40–80 KB per workspace) or opaque single-blob KV table (loses `UNIQUE(slug)`, `UNIQUE(scope, op_id)`, and `ON DELETE CASCADE`).
*Introduced by*: 261227-lty5-grid-store-embedded-sqlite

### Lazy `ensureOpen()` with Non-Destructive First-Open Legacy JSON Auto-Import
**Decision**: Keep `NewStore(dir string) *Store` non-erroring via lazy mutex-guarded `ensureOpen()`, which on first open when `state.db` is absent validates and imports any existing legacy JSON files in a single SQLite transaction while leaving legacy files untouched on disk.
**Why**: Preserves every existing Go caller signature unchanged, upgrades existing installs automatically with zero manual steps, and keeps rollback atomic (removing `state.db` restores pre-upgrade files).
**Rejected**: Changing `NewStore` to return `(*Store, error)` (breaks callers across `api`, `cmd/xk`, `autopilot`, `riff`) or deleting legacy JSON files immediately on import (destroys easy rollback).
*Introduced by*: 261227-lty5-grid-store-embedded-sqlite

### Idempotency Ring Evaluated Before CAS `expected_rev`
**Decision**: Store a bounded 128-entry `op_id -> {rev, digest, result_json, created_at}` ring per scope (`'host'` or `<ws_id>`) in the `idempotency` table and evaluate it inside the `BEGIN IMMEDIATE` transaction before checking `expected_rev == current.rev`.
**Why**: If a client's HTTP response drops after commit, the client retries the exact same request carrying the original `expected_rev` and `op_id`. Checking `op_id` first replays the committed result idempotently rather than spuriously failing with `409 Conflict`, while a reused `op_id` with a different SHA-256 request digest still fails closed with `409`.
**Rejected**: Checking CAS before `op_id` (defeats retry idempotency after a post-commit drop) or unbounded in-memory dedup maps (violates Constitution §II across daemon restarts).
*Introduced by*: 261227-ccfm-grid-workspace-store-legacy-bridge

### Lazy Detached Per-Workspace `hexomuxd` Daemons (`mux_id`)
**Decision**: Spawn one `hexomuxd` per workspace under `<state>/mux/<mux_id>/` in its own session (`Setsid: true`) lazily when the first terminal is created, storing `mux_id` directly on `TerminalResource`.
**Why**: Empty workspaces and webview/vscode/gui-only tabs consume zero `hexomuxd` processes; per-workspace daemons provide fault isolation and rolling/canary `hexomuxd` upgrades; `Setsid` guarantees `hexomuxd` survives Go daemon restarts; storing `mux_id` on `TerminalResource` enables cross-workspace moves without schema changes.
**Rejected**: One global host `hexomuxd` (single blast radius, blocks canary upgrades) or eagerly starting `hexomuxd` on workspace creation (wastes processes on empty/webview-only workspaces).
*Introduced by*: 261227-ccfm-grid-workspace-store-legacy-bridge

### Reference-Checked `MuxManager.Stop(muxID)` on Workspace Delete
**Decision**: Promote `MuxManager.Stop(muxID)` for production teardown and invoke it from `Service.DeleteWorkspace` only after verifying no remaining workspace in `state.db` references `muxID` (either as workspace `mux_id` or on any `TerminalResource.MuxID`).
**Why**: Prevents detached `Setsid` `hexomuxd` daemons from leaking after workspace deletion while preserving live PTYs that were atomically moved to a sibling workspace.
**Rejected**: Killing `doc.MuxID` unconditionally (would kill terminals moved to another workspace) or relying on OS process-group teardown (violates Constitution §II/§VI restart survival for active workspaces).
*Introduced by*: 261228-vuei-grid-terminal-perf-webview-teardown

### Relational Plan Binding & Issue Link Columns Synced Atomically with `doc_json`
**Decision**: Persist `plan_project_slug` on `workspaces` (partial index) and tab/surface `plan_issue_key` links in `plan_issue_links (workspace_id, tab_id, surface_id, plan_issue_key)` with `ON DELETE CASCADE`, synchronized inside the same `BEGIN IMMEDIATE` transaction as `doc_json` and backfilled idempotently in `bootstrapSchema` via `PRAGMA table_info(workspaces)`.
**Why**: Supports indexed SQLite Plan Machine binding/tab queries without scanning or deserializing every workspace document while preventing JSON/relational drift and avoiding ORM or migration frameworks (Constitution §II).
**Rejected**: Querying `doc_json` on every `ListPlanBindings` / `planWatcher` pass, or storing bindings outside `WorkspaceDoc` (breaks single-document CAS snapshots).
*Introduced by*: 261229-c46h-grid-plan-machine-riff-operator

### Durable `host_id` in `meta` and fail-closed `schema_version` guard
**Decision**: Persist `host_<ULID>` in `state.db`'s existing `meta` table via `INSERT OR IGNORE`, and inspect `meta['schema_version']` ahead of `bootstrapSchema` DDL and inside `withImmediateTx` so `schema_version > SchemaVersion1` returns `*IncompatibleSchemaError` on writes while skipping WAL truncation on `Close()` and keeping read-only queries operational.
**Why**: Reuses the sole Constitution §II SQLite authority so `gridd` and `grid serve` share one host identity without introducing a second file, and prevents a rolled-back binary from silently downgrading or corrupting a newer schema's database.
**Rejected**: Storing `host_id` in a separate file (can drift across state snapshots or fail atomicity) or aborting `ensureOpen()` completely on future schemas (blocks read-only diagnostics and `/api/health`).
*Introduced by*: 261230-glez-headless-gridd-server-negotiation

### Independent OS Jobs for `gmuxd` Engines (`systemd-run --user` / State-Home `launchd` Plist)
**Decision**: Spawn per-workspace `gmuxd` engines into independent transient systemd user units (`grid-mux-<mux_id>.service`) on Linux and independent state-home launchd jobs (`<state>/launchd/mux/ai.shll.grid.mux.<mux_id>.plist`, never under `~/Library/LaunchAgents`) on macOS, falling back to `Setsid: true` only when no OS user manager is reachable or in isolated test rigs.
**Why**: A separate process group (`Setsid`) stays inside the parent unit's cgroup on Linux and is killed by systemd cleanup; an independent transient unit/job gives each workspace engine a lifetime completely decoupled from `gridd` stop, crash, restart, or upgrade while keeping non-systemd hosts and tests hermetic via the `Setsid` fallback.
**Rejected**: Relying solely on `KillMode=process` + `Setsid: true` (fails under default cgroup teardown / `systemctl kill --kill-who=all` and provides no OS-level unit visibility) or placing engine plists in `~/Library/LaunchAgents` (would eagerly auto-launch empty/stopped workspaces at login).
*Introduced by*: 261230-1ihi-supervise-gridd-independent-engines

### Schema v2 + Continuous OS Locks for Obsolete-Writer Defense-in-Depth
**Decision**: Bump `state.db` `schema_version` from `1` to `2` (strictly additive, with `meta.sole_writer = 'server'`) AND hold continuous OS `flock`s in `serverboot.Run` on `grid/server.lock`, `operator/state.yaml.lock`, `cron/.lock`, and the `cron/` directory inode while serializing in-process server mutations with Go mutexes.
**Why**: Legacy Schema v1 `gridstore` binaries fail closed on `schema_version > 1` (`*IncompatibleSchemaError` / HTTP `426`) even while the server is down, and legacy `operator`/`cron` CLI binaries fail closed on held OS flocks (`ErrBusy` / `ErrTickHeld` / `ErrEntriesBusy`). Together they fence out obsolete writers across all three durable stores without violating Constitution §II's narrow SQLite carve-out.
**Rejected**: Migrating `operator/state.yaml` and `cron/*.yaml` into SQLite tables (violates Constitution §II's plain-file principle for non-workspace state) or relying solely on `server.lock` (invisible to legacy pre-lock binaries).
*Introduced by*: 261230-0yts-server-sole-writer-scheduler
