---
type: memory
description: "Store layout, schema v2 & isolated v3 store, exclusive writer lock, host identity, ID retirement, transactions, replay and recovery."
---
# SQLite workspace store

**Domain**: grid

`app/backend/internal/gridstore` implements Grid's durable embedded SQLite store (`state.db`, Constitution §II narrow carve-out) — the workspace authority for Grid workspaces, ordered tabs, split/stack layout trees, typed surfaces, Plan Machine bindings/issue links, and backing resources under `$XDG_STATE_HOME/grid/grid/`, joined at read time with live `shllai/gmux` (`gmuxd`) instances, read-only `manifest.json` fallback, ephemeral `/ws/grid/terminals` viewer registrations, and sharded Constitution §X agent-state sidecars.

## On-Disk Layout

```text
$XDG_STATE_HOME/grid/
├── grid/
│   ├── server.lock                    # exclusive non-blocking OS flock + JSON owner metadata (0600)
│   ├── state.db                       # single embedded SQLite DB (0600 inside 0700 dir; WAL + FULL)
│   ├── state.db-wal                   # bounded SQLite write-ahead log
│   └── state.db-shm                   # SQLite WAL shared-memory index
├── mux/
│   ├── gmux.sock                      # single host gmuxd Unix socket
│   ├── manifest.json                  # host gmuxd restorable terminal manifest
│   ├── gmuxd.pid                      # host gmuxd PID
│   ├── gmuxd.meta.json                # host gmuxd supervision sidecar ({pid, spawn_mode, unit, bin_path, started_at})
│   ├── gmuxd.log                      # stdout/stderr append log
│   └── gmuxd.start.lock               # single-flight spawn flock
└── agent-state/
    └── <terminal_id>.json             # Constitution X ephemeral agent-hook telemetry sidecars (plain JSON)
```

Leaf directories resolve through `internal/apphome` (`GridDir()`, `MuxDir()`, `AgentStateDir()`).

## Embedded SQLite Engine & Schema

- **Opening the store.** `NewStore` opens lazily using `modernc.org/sqlite` through `database/sql`. `OpenReadOnlyStore` and `OpenDefaultReadOnlyStore` serve inspection and offline recovery. They use `mode=ro`, avoid bootstrap and reject writes. The writable store creates the schema and persists the host ID once.
- **Connection PRAGMAs & locking**: The first two settings apply to all opens. Read-only opens set `mode=ro`. Writable opens also configure WAL, synchronous mode, checkpointing and transaction mode.
  - `_busy_timeout=5000` (`PRAGMA busy_timeout=5000`)
  - `_journal_mode=WAL` (`PRAGMA journal_mode=WAL`)
  - `_synchronous=FULL` (`PRAGMA synchronous=FULL`)
  - `_foreign_keys=ON` (`PRAGMA foreign_keys=ON`)
  - `_pragma=wal_autocheckpoint(1000)` (`PRAGMA wal_autocheckpoint=1000`)
  - `_txlock=immediate` (`BEGIN IMMEDIATE` for write transactions; `ReadOnly` transactions use deferred WAL read snapshots)
- **Bounded WAL checkpointing & hot-path isolation**: In addition to `wal_autocheckpoint=1000`, `Store` runs `PRAGMA wal_checkpoint(PASSIVE)` every `64` committed writes and `PRAGMA wal_checkpoint(TRUNCATE)` on `Close()`. `internal/gmux` is 100% free of `gridstore`, `database/sql`, and `sqlite` imports or calls; `/ws/grid/terminals` resolves public entity `target` IDs via `gridstore` only at `subscribe` time while keeping the frame hot path off SQLite.
- **Relational schema (`state.db`)**:
  - `meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)` — stores `schema_version` (`2`), `sole_writer` (`server`), durable `host_id` (`host_<ULID>`, inserted once with `INSERT OR IGNORE` and exposed via `Store.HostID()` / `Service.HostID()`), and `legacy_imported` marker.
  - `host (id INTEGER PRIMARY KEY CHECK (id = 1), schema_version INTEGER NOT NULL DEFAULT 1, rev INTEGER NOT NULL DEFAULT 0 CHECK (rev >= 0), updated_at TEXT NOT NULL, workspace_order_json TEXT NOT NULL)` — singleton host ordering and revision.
  - `workspaces (id TEXT PRIMARY KEY, slug TEXT NOT NULL UNIQUE, name TEXT NOT NULL, mux_id TEXT NOT NULL, schema_version INTEGER NOT NULL DEFAULT 1, rev INTEGER NOT NULL CHECK (rev >= 0), updated_at TEXT NOT NULL, plan_project_slug TEXT NOT NULL DEFAULT '', doc_json TEXT NOT NULL)` — indexed workspace columns (including partial index `idx_workspaces_plan_project` on `plan_project_slug WHERE plan_project_slug != ''`) with `doc_json` persisted through `codec.go`'s private storage representation (`storedWorkspaceDoc` / `storedTerminalResource`) so `terminal_id` and `last_incarnation` stay durable on disk while remaining `json:"-"` on public wire structs (the legacy `mux_id` column stores empty string internally and is never exposed publicly).
  - `plan_issue_links (workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, tab_id TEXT NOT NULL, surface_id TEXT NOT NULL DEFAULT '', plan_issue_key TEXT NOT NULL, PRIMARY KEY (workspace_id, tab_id, surface_id))` — indexed on `(workspace_id, plan_issue_key)` (`idx_plan_issue_links_ws_key`), storing tab-level (`surface_id = ''`) and surface-level (`surface_id = sfc_<ulid>`) issue links synchronized atomically inside the same `BEGIN IMMEDIATE` transaction as `doc_json` across `CreateWorkspace`, `updateWorkspaceRowTx`, `MutateTwoWorkspaces`, and `importLegacyIntoDB`. `bootstrapSchema` inspects `PRAGMA table_info(workspaces)` and `sqlite_master` to idempotently add `plan_project_slug` and backfill both `plan_project_slug` and `plan_issue_links` from existing `doc_json` rows on pre-existing v1 `state.db` files before creating `idx_workspaces_plan_project`.
  - `idempotency (seq INTEGER PRIMARY KEY AUTOINCREMENT, scope TEXT NOT NULL, workspace_id TEXT REFERENCES workspaces(id) ON DELETE CASCADE, op_id TEXT NOT NULL, digest TEXT NOT NULL, rev INTEGER NOT NULL, result_json TEXT NOT NULL, created_at TEXT NOT NULL, UNIQUE (scope, op_id), CHECK ((scope = 'host' AND workspace_id IS NULL) OR (scope = workspace_id)))` — indexed on `(scope, seq DESC)`.
  - `closed (workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, id TEXT NOT NULL, closed_at_ns INTEGER NOT NULL, kind TEXT NOT NULL CHECK (kind IN ('tab', 'surface')), entry_json TEXT NOT NULL, PRIMARY KEY (workspace_id, id))` — indexed on `(workspace_id, closed_at_ns DESC)`.

## Exclusive Server Writer Lock, Schema v2, and Migration Preflight

- **Exclusive Writer Lock (`lock.go`)**: `AcquireWriterLock(gridDir, WriterLockOwner) (*WriterLock, error)` takes a non-blocking exclusive OS flock (`filelock.TryExclusive` on `<gridDir>/server.lock`, mode `0600`) and atomically writes `WriterLockOwner` JSON (`lock_version: 1`, `pid`, `host_id`, `server_mode`, `version`, `bind_addr`, `started_at`) while holding the lock. On contention (`filelock.ErrBusy`), it reads the active owner metadata and returns `*WriterLockError{Path, Owner, Err: ErrWriterLockHeld}`. `UpdateOwner` refreshes owner metadata in place (e.g. `host_id` and actual `bind_addr`), `Release` clears owner metadata while still holding `LOCK_EX` before unlocking/closing without unlinking the inode, and `ProbeWriterLock(gridDir)` inspects `<gridDir>/server.lock` read-only via `probeLockFile` without creating directories or mutating state.
- **Migration Preflight (`preflight.go`)**: `EvaluateWriterPreflight(ctx, WriterPreflightOptions) WriterPreflightReport` performs a side-effect-free inspection of `state.db` (via `OpenReadOnlyStore` + `ReadMetaInfo`), `server.lock` (`ProbeWriterLock`), local `GET /api/health` (`capabilities.soleWriter`), `cron/*.yaml` (scanning for deprecated `run: operator-loop` entries), and external `operator`/`cron` lock files held while `server.lock` is unheld. Closed-set types with `Parse*` and `//exhaustive:enforce`:
  - `WriterPreflightStatus` (`ParseWriterPreflightStatus`): `clean` | `upgrade_ready` | `obsolete_writers_detected` | `incompatible_schema`.
  - `ObsoleteWriterKind` (`ParseObsoleteWriterKind`): `obsolete_server` | `schema_v1_unmigrated` | `legacy_cron_operator_loop` | `foreign_state_lock` | `stale_lock_owner`.
  - `WriterPreflightReport` carries `{Status, SchemaVersion, SupportedSchemaVersion, SoleWriterActive, LockOwner, Findings: []ObsoleteWriterFinding{Kind, Target, Detail, Remedy}}` and backs `grid doctor [--json]` `"sole-writer preflight"`.

## Single-Transaction ACID Store, CAS, Idempotency & Undo Ring

- **Fresh reads & parameterized queries**: Every `ReadHost`, `ReadWorkspace`, `ListWorkspaceIDs`, `ResolveWorkspaceID`, `ListClosed`, `LoadClosed`, `CheckOpReplay`, and `LookupOp` reads `state.db` directly via parameterized `?` queries with zero authoritative in-memory document cache so external writers (`grid` CLI or concurrent `Store` instances) win immediately (Constitution §II). `LookupOp(opID, scope)` resolves optional `scope` (`"host"`, `ws_id`/slug, or `""` to return the newest matching entry across scopes) and returns `(IdempotencyEntry, bool, error)`; `RecordOp(scope, op, rev, resultJSON)` persists a committed idempotency entry inside `withImmediateTx` (idempotent on matching digest, `*IdempotencyConflictError` on mismatch).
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

## Why retries work

Receipt lookup happens before the revision check. A caller that lost the reply to a successful write still has its initial revision. Checking that revision first would report a conflict for the caller’s own completed operation. Reusing a key for a different payload instead returns a digest mismatch.

A writer lock protects a running instance. The schema guard also protects a stopped installation from a writer that only understands the earlier store. `meta.schema_version` is 2 while the host and workspace JSON documents still use version 1. Verify these independently when diagnosing a rejected open.

See [workspace layout](/grid/workspaces.md) for document invariants and [terminal lifetime](/grid/terminal-lifetime.md) for process reconciliation.

## Design Decisions

### Storage-Private `TerminalResource` Engine Fields vs. Public Wire JSON
**Decision**: Keep `TerminalID` and `LastIncarnation` persisted inside `state.db` (`workspaces.doc_json`) via `internal/gridstore/codec.go`'s private storage codec while marking public wire serialization free of `mux_id`, `terminal_id`, `last_incarnation`, and `incarnation`, and scrubbing the 16-byte HMXP v1 `TerminalRef` prefix on `/ws/grid/terminals` outbound binary frames (`terminal_id = 0`, `incarnation = per-stream monotonic generation`).
**Why**: Makes leakage of private engine IDs structurally impossible across every HTTP endpoint, WebSocket frame, CLI output, and MCP receipt while preserving `gridd` restart reconciliation, server-side incarnation verification, and frozen HMXP v1 binary frame decoding.
**Rejected**: Ad-hoc field stripping in individual handlers (error-prone as new endpoints serialize `WorkspaceDoc`) or keeping `terminalId`/`incarnation` on `/ws/grid/terminals` control frames (leaks engine slots to clients).
*Introduced by*: 261231-7k8f-host-gmuxd-remove-detach-hide-ids

## Isolated Schema v3 Store (`internal/gridpages`)

`app/backend/internal/gridpages` implements the clean-break Grid Pages schema v3 SQLite store (`meta.schema_version = 3`, one durable singleton Workspace per host, Pages, ordered split Pane trees, Tabs, public ID registry/retirement, and host-scoped idempotency receipts) alongside isolated API v2 HTTP handlers in `app/backend/api/grid_v2.go` and `app/backend/api/grid_v2_terminals.go` (pending global startup and router activation).

- **Fail-closed schema v3 guard (`sqlite.go`)**: Opening an existing `state.db` probes `meta.schema_version` read-only (`mode=ro`) before opening writable. Any stored version other than `3` (or missing `meta`) returns `*IncompatibleSchemaError` (`426 incompatible_schema_version`) without altering `state.db` bytes; corrupt files return `*CorruptError` (`500 store_corrupt`) without unlinking or truncating. Fresh stores initialize inside one `BEGIN IMMEDIATE` transaction (WAL + `synchronous=FULL` + `foreign_keys=ON` + `busy_timeout=5000`, `wal_checkpoint(PASSIVE)` every 64 writes, `TRUNCATE` on `Close()`).
- **Schema v3 tables (`schema.go`)**:
  - `meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)` — `schema_version = '3'`, `sole_writer = 'server'`, and durable `host_id` (`host_<12>` allocated once via `gridv2.AllocateID`).
  - `id_registry (id TEXT PRIMARY KEY, kind TEXT NOT NULL CHECK (kind IN ('host', 'page', 'tab')), state TEXT NOT NULL CHECK (state IN ('active', 'retired')), created_at TEXT NOT NULL, retired_at TEXT NOT NULL DEFAULT '')` — enforces host-wide uniqueness across both active and durably retired public IDs via `ReserveIDTx` (mapping unique constraint failures to `gridv2.ErrIDCollision` for `gridv2.AllocateID` collision retries up to `DefaultMaxIDReservationAttempts`, returning `500 id_reservation_exhausted` on exhaustion) and `RetireIDTx` (keeping closed Page/Tab IDs permanently unavailable and returning `404 not_found` with `retired: true`).
  - `workspace (id INTEGER PRIMARY KEY CHECK (id = 1), host_id TEXT NOT NULL UNIQUE REFERENCES id_registry(id), schema_version INTEGER NOT NULL DEFAULT 3 CHECK (schema_version = 3), rev INTEGER NOT NULL DEFAULT 1 CHECK (rev >= 1), updated_at TEXT NOT NULL, name TEXT, canonical_origin TEXT, default_cwd TEXT, agent_preset TEXT, operator_root TEXT, host_operator_tab_id TEXT NOT NULL DEFAULT '', selected_page_id TEXT, page_order_json TEXT)` — singleton host Workspace (`rev` starts at `1`). Writable opens check `PRAGMA table_info(workspace)` to add `host_operator_tab_id` idempotently on pre-existing v3 stores while keeping `schema_version = 3` and read-only opens non-mutating. `Store.SetHostOperator` validates `kind == "terminal"`, same-host ownership, CAS `expected_rev`, and optional `expected_operator_tab_id` (`261231-lxsu-role-based-operators-headless-chores`).
  - `pages (id TEXT PRIMARY KEY REFERENCES id_registry(id), title, focused_pane_id, focused_tab_id, layout_json, created_at, updated_at)` — stores each Page's split/pane `gridv2.LayoutNode` tree with strictly internal `pane_<ULID>` leaves.
  - `tabs (id TEXT PRIMARY KEY REFERENCES id_registry(id), page_id TEXT NOT NULL REFERENCES pages(id), kind CHECK (kind IN ('terminal', 'webview', 'plan', 'settings')), title, spec_json, terminal_id, last_incarnation, created_at, updated_at)` — private engine columns `terminal_id` (unique partial index `WHERE terminal_id != 0` enforcing 1:1 terminal-to-Tab) and `last_incarnation` stay strictly off wire JSON.
  - `idempotency (seq INTEGER PRIMARY KEY AUTOINCREMENT, op_id TEXT NOT NULL UNIQUE, digest, rev, result_json, created_at)` — bounded ring (`IdempotencyRingCap = 256`), checked **before** CAS so retries after `rev` advances replay with `idempotent_replay: true` (`200 OK`) and mismatched digests fail with `409 idempotency_conflict`.
- **Published transaction boundaries**: `StoreOptions.SchemaInitializers` runs external module DDL (plan tables) inside the same fresh schema v3 init transaction; `StoreOptions.BindingCleaner` (`gridv2.TabBindingCleaner.CleanupTabBindingsTx`) runs inside `CloseTab` and `ClosePage` SQLite transactions alongside clearing `workspace.host_operator_tab_id` (`ClearedHostOperator`) before deleting and retiring closed Tabs so any cleaner failure rolls back atomically; `Service` passes each closed terminal Tab's own `TabBindingCleanupResult` to `TabCloseHook`; `StoreOptions.PlanBindingsReader` populates `WorkspaceDoc.PlanBindings` within the same read/mutation transaction.

### Additive `workspace.host_operator_tab_id` Column in Schema v3
**Decision**: Store `host_operator_tab_id` on `workspace` with idempotent `PRAGMA table_info(workspace)` backfill on writable open, preserving `schema_version = 3`.
**Why**: Avoids schema v4 version-gate churn while keeping `WorkspaceDoc` reads, CAS `rev`, and `CloseTab`/`ClosePage` cleanup in one SQLite transaction.
**Rejected**: Bumping to schema v4 or storing Host Operator in a separate YAML file (loses single-transaction atomicity with Tab close).
*Introduced by*: 261231-lxsu-role-based-operators-headless-chores

## Implementation references

`261227-ccfm-grid-workspace-store-legacy-bridge`, `261229-c46h-grid-plan-machine-riff-operator`, `261231-7k8f-host-gmuxd-remove-detach-hide-ids`, SHL-139, SHL-196, SHL-204, [server negotiation](https://github.com/shllai/grid/pull/10), [writer and scheduler ownership](https://github.com/shllai/grid/pull/15), [CLI host routing](https://github.com/shllai/grid/pull/12)
