---
type: memory
description: "Workspace, tab, surface, resource and layout invariants, compatibility resolution, plan bindings and import."
---
# Workspace documents and addressing

**Domain**: grid

The active runtime store in `app/backend/internal/gridstore` uses schema v2 (multiple workspaces per host). The clean-break [Grid Pages design](../../specs/grid-pages/index.md) (`Workspace -> Page -> Pane -> Tab`) is implemented in isolated schema v3 modules under `app/backend/internal/gridpages` (singleton host Workspace, `pg_<12>` Pages, internal `pane_<ULID>` split trees, `tab_<12>` Tabs with solo/top-left/focused/tab-pane placement, same-host moves, canonical HTTPS FQDN `canonical_url` formatting and resolution, and transactional `TabBindingCleaner` close hooks) and `app/backend/api/grid_v2.go` / `grid_v2_terminals.go` ahead of global router cutover. Check `types.go`, `validate.go`, `internal/gridv2`, and `api/router.go` before choosing which identifiers to use in a client.

## Schema v2, Prefixed ULIDs, and Closed-Set Enums

- **Identifiers (`id.go`)**: Monotonic millisecond Crockford Base32 26-char ULIDs (`crypto/rand` + per-ms carry) with entity prefixes `host_` (`Host`), `ws_` (`Workspace`), `tab_` (`Tab`), `stk_` (`Stack`), `sfc_` (`Surface`), `res_` (`Resource`), and `op_` (`PrefixOp` via `NewOpID()` for idempotent operations). Strict allowlists (`ValidateHostID`, `ValidateID`, `ValidateWorkspaceSlug`, `ValidateTag`, `ValidateOpID`, `ValidateClosedID`) reject `/`, `\`, `..`, NUL, and control characters before any query or subprocess call (Constitution §I).
- **Closed-set enums (`types.go`, `idempotency.go`)**: Named Go string types with `String()` and `Parse*` functions enforced via `//exhaustive:enforce` switches:
  - `SurfaceKind`: `terminal | webview | vscode | gui`
  - `LayoutNodeType`: `split | stack`
  - `SplitDir`: `h | v`
  - `TerminalLiveState`: `live | exited | restorable | missing | daemon_unavailable`
  - `SurfaceLiveState`: `loading | ready | unreachable | blocked | code_server_unavailable | gui_unavailable`
  - `StoreHealth`: `ok | corrupt`
  - `LayoutAction`: `focus_stack | select_surface | reorder_stack | set_split_weights`
  - `ClosedKind`: `tab | surface`
  - `OpLookupStatus`: `committed | in_flight | unknown` (`ParseOpLookupStatus`)
  - `MuxSpawnMode`: `auto | systemd | launchd | direct`
  - `DaemonEngineStatus`: `running | not_started | engine_lost | unreachable`
- **Schema (`schema.go`, `codec.go`)**: `HostDoc` indexes `workspace_order` and `workspaces` summaries (`id`, `slug`, `name` — no `mux_id`). Each `WorkspaceDoc` stores workspace metadata (`default_cwd`, `agent_preset`, `operator_root`, `plan_project`, `ephemeral`, `protected`, `tag_styles`), `tab_order`, `tabs` (carrying `tags[]`, `color`, `marker`, `flair`, `note`, `role`, `owner`, `origin_group`, `agent_preset`, `plan_issue`, `operator_run`, `operator_workspace`, `legacy_window_id`, `focused_stack_id`, `layout`), `surfaces` (carrying optional `plan_issue`), and `resources` (`TerminalResource` with `spawn` and `legacy_pane_id` on public wire JSON, while `TerminalID` and `LastIncarnation` are `json:"-"` and persisted privately in `state.db` via `codec.go`; `WebviewResource`; `VSCodeResource`; `GuiResource`). Empty workspaces (`tab_order: []`) and zero-terminal tabs are valid first-class states.

## Structural Invariants & Layout Tree Operations

- **Validation (`validate.go`)**: `ValidateHost` enforces schema version 1, non-negative `rev`, `workspace_order` ↔ `workspaces` bijection, valid IDs/slugs, and host-wide slug uniqueness. `ValidateWorkspace` enforces schema version 1, `tab_order` ↔ `tabs` bijection, strict 1:1 `Surface` ↔ `Resource` bijection (unattached/orphaned resources are rejected), 1:1 single-placement of every `surface_id` across all tabs, non-empty `StackNode.surface_ids` containing `active_surface_id`, `SplitNode` children `>= 2` with positive weights summing to `1.0` within `1e-6`, and valid `focused_stack_id` references.
- **Layout mutations (`layout.go`)**: `DFSStacks`, `DFSSurfaces`, `FindStack`, `FindSurfaceStack`, `NormalizeWeights`, `InsertIntoStack`, `SplitStack`, `DetachSurface` (layout tree helper that prunes empty stacks, collapses single-child `SplitNode`s upward, and repairs `focused_stack_id`), `MoveSurface` (intra-tab or cross-tab move in one workspace mutation; moving a sole surface onto its own stack is a no-op), `ReorderStackSurfaces`, `SetSplitWeights`, `SelectSurface`, and `FocusStack`. Stack insertion/move `Index` fields use `*int` (`nil` appends; `0` inserts at front).

## Compatibility Bridges

- **URL target bridge (`resolve.go`)**: `ResolveTarget` (no `mux_id`) and `ResolveTerminalOwner(terminalID uint64)` emit canonical Grid paths `/workspace/{workspace_slug}/{tab_id}[#<surface_id>]` (aligned with `tabaddr.FormatCanonicalGridURL`, `grid tab url`, and frontend `lib/tab-ref.ts`) while resolving canonical `/workspace/{ws}/{tab_id}`, legacy `/grid/{ws}/{tab_id}`, 2-segment `/{ws}/{tab_id}`, and legacy numeric targets (`{N}`, `@{N}` via `tab.legacy_window_id`; `#%P` via `TerminalResource.legacy_pane_id`; `#web/<n>` and `#tty|terminal|code|vscode|web|webview|gui` in DFS order).
- **Presets (`presets.go`)**: `ResolveGridPreset` enforces 2-tier `Tab.agent_preset > Workspace.agent_preset` (`validate.ValidateAgentPresetName`); `ListPresetBindings` / `UpdatePresetBinding` back Settings preset rename/delete sweeps.
- **Plan Machine bindings, issue links & live inspection (`plan_links.go`)**: `Store` exposes `GetPlanProject`, `SetPlanProject` (validated via `validate.ValidatePlanID`, refusing `Protected` workspaces with `ErrProtected`), `ClearPlanProject`, `ListPlanBindings` (`workspace_slug -> plan_project_slug`), `ListWorkspaceSlugs`, `ListUserWorkspaceSlugs` (excluding protected workspaces), `GetOperatorRoot` (`OperatorRoot` falling back to `DefaultCwd`), `ListPlanIssueTabs` (joining `plan_issue_links` + `doc_json`, resolving primary terminal surface/`res_<ulid>`/`terminal_id`/`cwd`, and deduplicating `(tab_id, surface_id, issue_key)`), `SetTabPlanIssue` (validating `validate.ValidateIssueKey`), and `ClearTabPlanIssue` (targeting `tab_<ulid>` or `sfc_<ulid>`). `*Service` exposes `SnapshotWorkspacePanes` (`map[string]WorkspacePane` keyed by `sfc_<ulid>` with `Cwd`, `AgentState`, `PID`, `Dead`), `SnapshotHostPaneCwds`, and `CaptureTerminalTail` (non-fatal scrollback + initial `GridSnapshotMsg` via `gmuxd`, degrading to `""` when offline).
- **Operator bridge (`operator_bridge.go`)**: `SpawnOperatorTab` spawns operator terminals into Grid tabs stamped with `tags: [Group]`, `origin_group: Group`, `owner: "operator"`, `marker: "auto"`, `plan_issue`, and `note`, without dummy tmux sessions.
- **Read-only tmux import (`import_tmux.go`)**: `ImportTmuxSnapshot` translates a captured `snapshot.Snapshot` into a Grid `WorkspaceDoc`, preserving `legacy_window_id`/`legacy_pane_id`, session tags + `tag_styles`, and one-time `@rk_ses_agent_preset` propagation onto tabs lacking `@rk_win_agent_preset` without touching tmux or `snapshots/`.

### Relational Plan Binding & Issue Link Columns Synced Atomically with `doc_json`
**Decision**: Persist `plan_project_slug` on `workspaces` (partial index) and tab/surface `plan_issue_key` links in `plan_issue_links (workspace_id, tab_id, surface_id, plan_issue_key)` with `ON DELETE CASCADE`, synchronized inside the same `BEGIN IMMEDIATE` transaction as `doc_json` and backfilled idempotently in `bootstrapSchema` via `PRAGMA table_info(workspaces)`.
**Why**: Supports indexed SQLite Plan Machine binding/tab queries without scanning or deserializing every workspace document while preventing JSON/relational drift and avoiding ORM or migration frameworks (Constitution §II).
**Rejected**: Querying `doc_json` on every `ListPlanBindings` / `planWatcher` pass, or storing bindings outside `WorkspaceDoc` (breaks single-document CAS snapshots).
*Introduced by*: 261229-c46h-grid-plan-machine-riff-operator

The [SQLite store](/grid/grid-store.md) commits mutations. [Terminal lifetime](/grid/terminal-lifetime.md) covers the separate engine side effects. The schemas for the SQLite file and the documents inside it have independent versions.

## Implementation references

`261230-glez-headless-gridd-server-negotiation`, `261230-419k-cli-host-api-routing`, `261228-umbz-canonical-workspace-routes-url-classification`, `261229-c46h-grid-plan-machine-riff-operator`
