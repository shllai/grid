# Intake: Single Lazy gmuxd per Host, Remove CloseDetach & Hide Engine/Terminal IDs

**Change**: 261231-7k8f-host-gmuxd-remove-detach-hide-ids
**Created**: 2026-12-31

## Origin

Initiated from Linear plan **Grid Pages** (`960a9fcf1722`) — Issue **SHL-196** (Part 1 of 3 splitting SHL-185 into clean, independently reviewable PRs; zero-shim strict cutover; target base branch `main`).

> Issue Brief: SHL-196 — Single lazy gmuxd per host, remove CloseDetach & hide engine/terminal IDs
>
> Part 1 of 3 splitting SHL-185 into clean, independently reviewable PRs (zero-shim strict cutover).
>
> * Replace per-workspace `mux_id` daemon spawning with one lazy, independently supervised `gmuxd` per host (`$XDG_STATE_HOME/grid/mux/`). Empty workspaces and non-terminal-only tabs start zero `gmuxd` processes; `EnsureRunning` spawns the single host `gmuxd` lazily on first terminal creation using independent OS supervision (`systemd-run --user` / state-home `launchd` / `Setsid` fallback).
> * Keep engine and terminal identifiers (`mux_id`, `terminal_id`, `incarnation`) strictly private inside `gridd` / `state.db`. Remove them from all public HTTP responses, `/ws/grid/terminals` subscribe/control frames, viewer accounting, CLI output, and MCP results, addressing terminals by their public Grid entity ID (preparing directly for `tab_<ULID>` cutover in part 3).
> * Remove `CloseDetach`, `detached_resources`, `/resources/{resId}/attach`, and all legacy detach calls across backend, CLI, MCP, and in-tree frontend consumers outright. Explicit terminal close terminates ONLY that session while sibling terminals and the host `gmuxd` survive. Switching, moving, disconnecting, quitting Grid.app, or restarting `gridd` preserves running terminals. (SHL-186 owns active-work confirmation.)
> * Keep the revision buildable with passing CI. Use disposable `XDG_STATE_HOME` fixtures — do not reset live user data or stop live terminals.
>
> **Completion test** — Go tests including `-race` proving lazy single host `gmuxd` (zero processes until first terminal), zero `mux_id`/`terminal_id` leakage across HTTP/WS/CLI, explicit terminal close ending only that session while siblings and `gmuxd` survive, and `gridd` restart continuity.

## Why

1. **Per-workspace `gmuxd` daemons block Grid Pages' unified host workspace model.** In the client–server baseline, every Workspace spawned its own `gmuxd` daemon under `$XDG_STATE_HOME/grid/mux/<mux_id>/`. Under Grid Pages (`docs/specs/client-server.md`, `docs/specs/grid-pages/index.md`), a host has one shared Workspace with Pages and Tabs that move freely by layout transaction alone. Maintaining per-workspace `mux_id` daemons duplicates engine processes, requires cross-engine `mux_id` tracking on every `TerminalResource`, and complicates moves and teardown.
2. **Leaking private engine IDs couples clients to `gmuxd` internals.** Exposing `mux_id`, `terminal_id`, and `incarnation` across HTTP payloads, `/ws/grid/terminals` frames, viewer registries, CLI output, and MCP results encourages callers to address unstable engine slots instead of durable Grid entity IDs (`sfc_<ULID>` / `res_<ULID>` / `tab_<ULID>`). Keeping engine identity strictly inside `gridd` and `state.db` is the prerequisite for Part 3's `tab_<ULID>` canonical-address cutover.
3. **`CloseDetach` / `detached_resources` / `/attach` introduce split close semantics that conflict with Grid Pages.** Having both "detach view while keeping hidden PTY" and "terminate PTY" forces users and agents to reason about detached twins and orphan-PTY adoption. Under Grid Pages (`docs/specs/grid-pages/index.md` § What closes?), switching, moving, disconnecting, quitting `Grid.app`, or restarting `gridd` always preserves terminals, while an explicit close always terminates that terminal session cleanly (leaving sibling terminals and the host `gmuxd` alive).
4. **Why zero-shim strict cutover now:** Per `docs/specs/architecture.md` § Why a clean cutover?, maintaining dual address spaces, legacy `mux_id` aliases, or detach compatibility shims across the 3-part SHL-185 split adds complexity with no legacy external consumers to support.

## What Changes

### 1. Single Lazy, Independently Supervised Host `gmuxd` (`$XDG_STATE_HOME/grid/mux/`)

- **On-disk layout**: Replace per-workspace `$XDG_STATE_HOME/grid/mux/<mux_id>/` subdirectories with a single host engine directory directly under `$XDG_STATE_HOME/grid/mux/`:
  ```text
  $XDG_STATE_HOME/grid/
  ├── grid/
  │   ├── server.lock
  │   └── state.db
  ├── mux/
  │   ├── gmux.sock          # single host gmuxd Unix socket
  │   ├── manifest.json      # gmuxd restorable terminal manifest
  │   ├── gmuxd.pid          # host gmuxd PID
  │   ├── gmuxd.meta.json    # {pid, spawn_mode, unit, bin_path, started_at} (no mux_id)
  │   ├── gmuxd.log          # stdout/stderr append log
  │   └── gmuxd.start.lock   # single-flight spawn flock
  ├── launchd/
  │   └── mux/
  │       └── ai.shll.grid.mux.plist   # macOS state-home launchd plist (never ~/Library/LaunchAgents)
  └── agent-state/
      └── <terminal_id>.json # Constitution §X ephemeral agent-hook sidecars (host-unique terminal_id)
  ```
- **Socket resolution (`app/backend/internal/gmux/resolver.go`)**:
  - Replace per-`mux_id` `SocketResolver.SocketPath(muxID)` with host-scoped resolution: `HostSocketResolver` (`<apphome.StateDir()>/mux/gmux.sock`) and `BaseDirSocketResolver{BaseDir}` (`<BaseDir>/gmux.sock` for isolated tests).
  - Remove `ValidateMuxID` / `ErrInvalidMuxID` once all callers drop `mux_id` (or keep internal-only if nothing references it).
- **OS supervision naming (`app/backend/internal/buildid/buildid.go`, `app/backend/internal/gridstore/daemon.go`)**:
  - Linux (`systemd`): deterministic single unit `grid-mux.service` (`buildid.Current().SystemdMuxUnit = "grid-mux.service"`), launched via `systemd-run --user --no-block --unit=grid-mux.service` with `KillMode=process`, `CollectMode=inactive-or-failed`, `StandardOutput=append:<log>`, `StandardError=append:<log>`, and stripped `--setenv` passthrough.
  - macOS (`launchd`): deterministic single label `ai.shll.grid.mux` (`buildid.Current().LaunchdMuxLabel = "ai.shll.grid.mux"`), plist at `<state>/launchd/mux/ai.shll.grid.mux.plist` with `RunAtLoad: true`, `KeepAlive: false`, `AbandonProcessGroup: true`.
  - Direct fallback (`direct`): detached `SysProcAttr{Setsid: true}` for containers, non-systemd/non-GUI hosts, and isolated test rigs (`isIsolatedTestRig()`).
- **`MuxManager` API (`app/backend/internal/gridstore/daemon.go`)**:
  - `SocketPath() (string, error)`, `StateDir() (string, error)`, `StartLockPath() (string, error)`, `IsSocketPresent() bool`, `DialExisting(ctx) (*gmux.Client, error)`, `EnsureRunning(ctx) (*gmux.Client, error)`, `Stop() error`, `StopForTest()`.
  - **Lazy invariant**: Empty workspaces and non-terminal tabs (`webview`, `vscode`, `gui`) MUST start zero `gmuxd` processes. `EnsureRunning(ctx)` is called exclusively on terminal creation (`CreateTab` with terminal surface, `AddSurface` with terminal surface, `ReopenClosed` with terminal surface, `RespawnResource`, `riff.SpawnGrid`, `SpawnOperatorTab`).
  - **Always-persistent host manifest**: Launch `gmuxd --state-dir <muxDir> --shards 2` without per-workspace `--no-manifest`, because the host `gmuxd` is shared across durable and ephemeral workspaces.
  - **`Stop()` unit validation**: Validate `meta.Unit` against deterministic `SystemdHostMuxUnitName()` / `LaunchdHostMuxLabel()` before `systemctl --user stop` or `launchctl bootout`, falling back to `SIGTERM` → `SIGKILL` PID signaling and cleaning up `gmuxd.pid`, `gmuxd.meta.json`, and `gmux.sock`.
  - **`DeleteWorkspace` preserves host `gmuxd`**: Deleting a workspace best-effort closes ONLY that workspace's terminals (`CloseTerminal`) and NEVER stops the shared host `gmuxd`, so sibling workspaces and terminals survive untouched.
- **Agent-state sidecars (`app/backend/internal/gridstore/agentstate.go`, `app/backend/cmd/grid/agent_hook.go`)**:
  - Move sidecars from `<state>/agent-state/<mux_id>/<terminal_id>.json` to `<state>/agent-state/<terminal_id>.json`.
  - `AgentStatePath(baseDir, terminalID)`, `ReadAgentState(baseDir, terminalID)`, `ReadAllAgentStates(baseDir)`, `UpdateAgentState(baseDir, terminalID, fn)`.
  - `agent_hook.go` reads `GMUX_TERMINAL_ID` + `GMUX_TERMINAL_INCARNATION` (confirming `GMUX_SOCKET != ""`) without parsing a `<mux_id>` path segment.
  - `AgentStateSidecar` drops `MuxID` and marks `TerminalID`/`Incarnation` private (`json:"-"` on public API responses, or uses a public `PublicAgentState` projection without `mux_id`/`terminal_id`/`incarnation`).
- **Test/E2E cleanup hygiene**:
  - Update `reap_gmuxd_under` in `scripts/test-e2e.sh` and `scripts/demo.sh`, `reapGmuxdDir` in `app/frontend/tests/e2e/global-teardown.ts`, `scripts/run-check.test.mjs`, `app/desktop/tests/e2e/_bundled-two-hosts.ts`, `app/desktop/tests/e2e/bundled-ui-latency.mjs`, and `app/desktop/tests/e2e/bundled-navigation-resources.spec.ts` to reap/inspect `<state>/grid/mux/gmuxd.pid` directly (plus any legacy nested `<state>/grid/mux/*/gmuxd.pid` only if needed by shell tests).

### 2. Hide Engine & Terminal Identifiers (`mux_id`, `terminal_id`, `incarnation`) Strictly Inside `gridd` / `state.db`

- **Private storage vs. public wire separation (`app/backend/internal/gridstore/schema.go`, `store.go`, `reconcile.go`)**:
  - Remove `MuxID` from `WorkspaceSummary`, `WorkspaceDoc`, `TerminalResource`, `ReconciledHostWorkspace`, `DaemonHealth`, `ReconciledTerminal`, `ViewerSummary`, `ResolvedTarget`, and `AgentStateSidecar`.
  - Keep `TerminalID uint64` and `LastIncarnation uint64` strictly private inside `state.db` (`workspaces.doc_json`) via internal storage encoding/decoding in `internal/gridstore` (e.g. `TerminalResource` exposes `TerminalID` / `LastIncarnation` to Go code with `json:"-"` while `gridstore` marshals/unmarshals `workspaces.doc_json` and `closed.entry_json` using an internal persistence representation, OR explicit `PublicWorkspaceDoc` / custom JSON marshaling on public responses). Verify via unit and HTTP tests that `json.Marshal` of every API response contains ZERO occurrences of `"mux_id"`, `"muxId"`, `"terminal_id"`, `"terminalId"`, `"last_incarnation"`, or `"incarnation"`.
  - In `state.db` (`store.go`), keep Schema v2 compatibility: the `workspaces.mux_id` SQL column (if retained in DDL for existing schema structure) writes `""` / constant `"host"` internally and is never returned in any public struct; `ValidateHost` and `ValidateWorkspace` drop `ValidateMuxID` checks.
  - Replace `ReconciledWorkspace.Daemons map[string]DaemonHealth` with a single `ReconciledWorkspace.Engine *DaemonHealth` (omitting `mux_id`; retaining `reachable`, `status`, `pid`, `pid_alive`, `socket_present`, `spawn_mode`, `unit`, `error`).
  - `ReconciledHostWorkspace` drops `MuxID`, retaining `MuxRunning` (reflecting whether the host `gmuxd` is reachable).
  - `ReconciledTerminal` drops `MuxID`, `TerminalID`, `Incarnation`; retains `State`, `Cols`, `Rows`, `Title`, `ExitCode`, `Signal`, `Cwd`, `Argv`, `ShellPID`, `ForegroundPID`, `ForegroundComm`, `Labels`, `OwnerConnected`, `SubscriberCount`, `Viewers`, `Agent`, `ManifestCwd`, `ManifestArgv`.
  - `ResolveTerminalOwner(terminalID uint64)` in `gridstore/resolve.go` resolves owning `(WorkspaceDoc, *Tab, *Surface, bool, error)` across `state.db` by `terminalID` alone (no `muxID` parameter).
- **Public HTTP endpoints (`app/backend/api/grid_store.go`, `grid_terminals.go`, `grid_riff.go`, `internal/gridclient/client.go`)**:
  - `GET /api/grid/host`: no `mux_id` anywhere in `host` or `workspaces[]`.
  - `GET /api/grid/workspaces/{wsId}`: `engine` replaces `daemons`; no `mux_id`, `terminal_id`, `last_incarnation`, or `incarnation` anywhere in `workspace`, `surfaces`, `viewers`, or `agent`.
  - `GET /api/grid/resolve`: remove `expected_incarnation` query parameter; remove `mux_id`, `terminal_id`, `incarnation` from JSON response and `stale_target` error messages. Server still validates live `gmuxd` existence, running state, and stored `LastIncarnation` internally, returning `409 stale_target` with public entity ID when stale.
  - `GET /api/grid/terminals`: remove `mux_id` query parameter (keep optional `?workspace=`); remove `mux_id`, `terminal_id`, `incarnation` from `GridTerminalInfo`. Each entry is identified by its public Grid entity IDs (`workspace_id`, `workspace_slug`, `tab_id`, `surface_id`, `resource_id`, plus `target` = `surface_id`); skip unowned raw engine PTYs lacking a public Grid entity ID.
  - `POST /api/grid/terminals/{send,capture,await,kill}`:
    - Remove `mux_id`, `terminal_id`, and `expected_incarnation` from all request structs (`gridTerminalSendReq`, `gridTerminalCaptureReq`, `gridTerminalAwaitReq`, `gridTerminalKillReq` and matching `gridclient` structs).
    - Address terminals strictly by `target` (public Grid entity ID: `sfc_<ULID>`, `res_<ULID>`, `tab_<ULID>`, or canonical Grid URL/ref). Reject raw numeric terminal IDs with `400 invalid_request`.
    - Remove `mux_id`, `terminal_id`, and `incarnation` from all response structs (`gridTerminalSendResp`, `gridTerminalCaptureResp`, `gridTerminalAwaitResp`, kill JSON map, and `gridclient` structs) and from error strings.
    - Server resolves `target` via `state.db` to private `(terminal_id, last_incarnation)` and verifies `info.Ref.Incarnation == tr.LastIncarnation` internally before mutating/delivering (fail-closed `409 stale_target` on mismatch).
  - `POST /api/grid/riff` (`internal/riff/grid.go`, `api/grid_riff.go`): remove `MuxID` (`mux_id`) and `TerminalIDs` (`terminals`) from `riff.GridResult`; keep public `WorkspaceID`, `WorkspaceSlug`, `TabID`, `SurfaceIDs`, `ResourceIDs`, `URL`, `WorktreePath`, `Branch`.
- **`/ws/grid/terminals` WebSocket protocol & viewer accounting (`app/backend/api/gmux_ws.go`, `gmux_ws_sched.go`, `gmux_viewers.go`)**:
  - **Subscribe request**:
    ```json
    {
      "op": "subscribe",
      "id": 1,
      "target": "sfc_01J...",
      "priority": "high",
      "maxFps": 60,
      "readOnly": false,
      "takeOwnership": false,
      "includeEvents": true
    }
    ```
    Accepts `sfc_<ULID>`, `res_<ULID>`, or `tab_<ULID>` (resolving a tab to its primary/active terminal surface). Rejects missing/unknown/non-terminal `target` with a stream-level `error` frame. Rejects legacy `muxId`/`terminalId` (no shim).
  - **Subscribed response**:
    ```json
    {
      "op": "subscribed",
      "id": 1,
      "target": "sfc_01J...",
      "priority": "high",
      "effectiveMaxFps": 60,
      "isOwner": true
    }
    ```
  - **Client input/resize/scrollback frames** (`inputText`, `inputKey`, `inputPaste`, `inputRaw`, `inputMouse`, `inputFocus`, `resize`, `scrollbackGet`): drop `incarnation` from the JSON frame. `gridWSConn` stores `st.incarnation` privately on `gridStream` (seeded on `Subscribe` from `resp.Ref.Incarnation` and verified against `state.db`'s `LastIncarnation`) and sends `gmux.TerminalRef{TerminalID: st.terminalID, Incarnation: st.incarnation}` to `gmuxd`. If the terminal respawns externally, `gmuxd` rejects the stale `Ref` with `IncarnationMismatch`, which `gridd` surfaces as `{ op: "error", id, code: "IncarnationMismatch", message: "terminal session restarted; resubscribe required" }` without leaking any numeric IDs.
  - **Server push control frames** (`stateChanged`, `terminalEvent`): drop `terminalId` and `incarnation`; emit `{ op: "stateChanged", id, state, exitCode, signal }` and `{ op: "terminalEvent", id, eventSeq, event }`.
  - **Binary frames** (`GRID_SNAPSHOT`, `GRID_UPDATE`, `SCROLLBACK_PAGE`): scrub the 16-byte HMXP v1 `TerminalRef` header in `encodeGridBinaryFrame` (zero bytes `0..8` for `terminal_id`, write stream-local monotonic generation `1, 2, ...` into bytes `8..16` for `incarnation`) so private `gmuxd` identifiers never cross the WebSocket even inside binary frames while preserving HMXP v1 binary decoding and `GridTerminalState` generation resets.
  - **Single host Unix socket per WS connection**: replace `hc.muxClients map[string]*muxClientEntry` with a single lazy `hc.muxClient *muxClientEntry` dialed to the host `gmuxd` socket.
  - **Viewer accounting (`api/gmux_viewers.go`, `gridstore/reconcile.go`)**:
    - Key `GmuxViewerRegistry` by `(clientID, targetID)` where `targetID` is the canonical public surface/entity ID (`sfc_<ULID>`).
    - `GmuxViewer` and `gridstore.ViewerSummary` expose `clientId`/`client_id`, `targetId`/`target_id` (or `surface_id`), `isOwner`/`is_owner`, `priority`, `device`, `peer`, `connectedAt`, `lastActiveAt` — ZERO `muxId`/`mux_id`, `terminalId`/`terminal_id`, or `incarnation` fields.
    - `ViewerLookup` interface becomes `ViewersFor(targetID string) []ViewerSummary`.
- **CLI & MCP surface (`app/backend/cmd/grid/`, `app/backend/internal/daemon/autostart/diagnose.go`, `app/backend/internal/mcp/`)**:
  - `cmd/grid/grid.go`: remove `MUX` column (`ws.MuxID`) from `grid ws list`; remove `--expected-incarnation` from `grid resolve`.
  - `cmd/grid/mux.go` & `cmd/grid/mux_grid.go`:
    - Remove `--mux` and `--expected-incarnation` flags.
    - `grid mux panes`: columns become `WORKSPACE\tTAB\tSURFACE\tSTATE\tAGENT\tCOMMAND\tCWD` (and JSON rows carry public workspace/tab/surface IDs, zero `mux_id`/numeric `terminal_id`).
    - `grid mux capture`: text header prints `--- terminal <target> ---` (no `(mux <mux_id>)`).
    - `grid mux send`: JSON receipt `Server` carries workspace slug (never `mux_id`); `--await` passes `target` (never `mux_id`/`terminal_id`/`incarnation`).
    - Self-target when invoked inside a local Grid terminal with no explicit target: resolve `GMUX_TERMINAL_ID` via read-only `state.db` (`ResolveTerminalOwner(termID)`) to the public `sfc_<ULID>` and pass that `target` to the Host HTTP API.
  - `cmd/grid/tab_url.go`, `cmd/grid/gig_context.go`, `cmd/grid/plan.go`: resolve local Grid terminal context via `ResolveTerminalOwner(termID)` (no `mux_id` extraction from `GMUX_SOCKET`, no `ws.MuxID == sock` comparison).
  - `cmd/grid/riff.go`: text summary uses `len(r.SurfaceIDs)` instead of `len(r.TerminalIDs)`.
  - `cmd/grid/daemon_supervise.go` & `internal/daemon/autostart/diagnose.go`:
    - `DiagnoseReport` carries a single host `Engine DiagnoseEngineReport` (no `mux_id`; no per-workspace `Engines` fan-out).
    - `DiagnoseTerminalReport` replaces `terminal_id`/`incarnation` with public `workspace_slug`, `tab_id`, `surface_id` (plus `state`, `shell_pid`, `foreground_pid`, `foreground_comm`, `cwd`).
    - `grid daemon diagnose` text output prints single host engine status and public terminal identifiers without `mux_id`/`terminal_id`/`incarnation`.
  - `internal/mcp/`: audit `policy.go` and tool results so no MCP schema, flag, or JSON result exposes `mux_id`, `terminal_id`, `incarnation`, `--mux`, `--expected-incarnation`, `detach`, or `attach`.

### 3. Remove `CloseDetach`, `detached_resources`, `/resources/{resId}/attach`, and All Legacy Detach Calls

- **Backend removal (`internal/gridstore`, `api`)**:
  - Remove `CloseDetach` and `CloseMode` / `ParseCloseMode` from `internal/gridstore/types.go` (and `CloseReq.Mode` from `service.go` — or reject `"detach"` fail-closed if unknown/mode is sent; strict zero-shim cutover removes `Mode` from `CloseReq` and makes `CloseSurface` / `CloseTab` unconditionally terminate).
  - Remove `AttachResourceReq` and `Service.AttachResource` from `internal/gridstore/service.go`.
  - Remove `POST /api/grid/workspaces/{wsId}/resources/{resId}/attach` from `api/router.go` and `handleGridResourceAttach` from `api/grid_store.go`.
  - Remove `DetachedResources`, `UnattachedTerminals`, `ReconciledResource`, and `TerminalUnattached` from `internal/gridstore/reconcile.go` and `types.go`.
  - Tighten `ValidateWorkspace` (`internal/gridstore/validate.go`) to enforce strict 1:1 bijection between `doc.Surfaces` and `doc.Resources` (reject unattached/orphaned resources).
  - Explicit terminal close (`CloseSurface`, `CloseTab`, `POST /api/grid/terminals/kill`): atomically removes the surface/tab + resource (recording `ClosedEntry` for closed-tab reopen without leaving any detached PTY running) and calls `CloseTerminal` ONLY for that closed terminal(s) on the host `gmuxd` — sibling terminals and the host `gmuxd` stay alive.
  - Retain `GET /api/grid/workspaces/{wsId}/closed` and `POST /api/grid/workspaces/{wsId}/closed/{closedId}/reopen` (spawning a fresh terminal from `Spawn` spec on reopen, with zero private engine IDs exposed in JSON).
- **Frontend & Desktop removal (`app/frontend/src/`, `app/desktop/src/`)**:
  - `app/frontend/src/api/grid-client.ts`: remove `AttachResourceRequest`, `attachResource()`, and `mode` from `CloseSurfaceRequest`/`CloseTabRequest`; update `closeSurface`/`closeTab` calls.
  - `app/frontend/src/types/grid.ts`: remove `mux_id`, `terminal_id`, `last_incarnation`, `incarnation`, `detached_resources`, `unattached_terminals`, `ReconciledResource`, `daemons`, `CloseMode`; add `engine?: DaemonHealth` on `ReconciledWorkspace` and `target_id` on `ViewerSummary`.
  - `app/frontend/src/contexts/grid-workspace-context.tsx`: remove `attachResource` and detach-undo re-attach logic; explicit close always terminates.
  - `app/frontend/src/components/grid/`:
    - `grid-workspace-page.tsx`, `grid-sidebar.tsx`, `grid-stack.tsx`, `grid-stage.tsx`, `grid-empty-states.tsx`: remove Detached Resources tray, Unattached Terminals / Adopt UI, `onAttachResource`, `onAdoptUnattached`, and detached/unattached command palette groups.
    - `grid-close-dialog.tsx`: remove Detach vs Terminate choice; close action terminates directly (SHL-186 owns the new active-work confirmation UX).
    - `grid-status-bar.tsx`: display single host engine health (`workspaceData?.engine`) without `mux_id`, `terminal_id`, `incarnation`, or unattached terminals.
    - `grid-surface-state-overlay.tsx`: remove `muxId`, `terminalId`, `incarnation` props and text.
    - `grid-terminal-surface.tsx`, `grid-active-terminal.ts`: pass public `target={surface.id}` (`sfc_<ULID>`) to `<GridTerminal>` and `draftKey: grid:${surface.id}`; replace `data-mux-id`/`data-terminal-id`/`data-incarnation` with `data-target` / `data-surface-id`.
  - `app/frontend/src/lib/gmux/` & `app/frontend/src/components/grid-terminal/`:
    - `types.ts`, `grid-mux.ts`: `SubscribeOptions` takes `{ target: string, ... }`; remove `muxId`, `terminalId`, `incarnation` from `GridWsClientControl`, `GridWsServerControl`, and `GridStreamHandle`; `GridTerminalState.applyTerminalEvent` deduplicates by `eventSeq` on the active stream generation without requiring `terminalId`/`incarnation` on JSON control frames.
    - `grid-terminal.tsx`, `grid-terminal-harness.tsx`: replace `muxId`/`terminalId`/`incarnation` props with `target: string`; update harness URL params to accept public Grid entity IDs (`?t=sfc_...,sfc_...`).
  - Update all affected Go tests, Vitest unit tests, Playwright E2E specs (`grid-workspace.spec.ts`, `grid-terminal.spec.ts`, `grid-sidebar.spec.ts`, etc.), demo specs (`grid-workspace.demo.ts`, `grid-terminal-renderer.demo.ts`), and desktop E2E tests (`_bundled-two-hosts.ts`, `bundled-navigation-resources.spec.ts`, `bundled-recovery-and-sync.spec.ts`).

### 4. Completion Test Suite (Go `-race` + CI)

Add/update focused Go tests (run with `just test-backend-race`) using disposable `XDG_STATE_HOME` fixtures proving all four acceptance criteria:
1. **Lazy single host `gmuxd`**: creating empty workspaces and webview/vscode/gui-only tabs starts ZERO `gmuxd` processes (no `gmux.sock`, no `gmuxd.pid`); creating terminals across multiple tabs and multiple workspaces starts EXACTLY ONE `gmuxd` process under `<state>/grid/mux/` (same PID, same socket).
2. **Zero `mux_id`/`terminal_id`/`incarnation` leakage**: assert raw JSON payloads across `GET /api/grid/host`, `GET /api/grid/workspaces/{ws}`, `GET /api/grid/resolve`, `GET /api/grid/terminals`, `POST /api/grid/terminals/{send,capture,await,kill}`, `POST /api/grid/riff`, `/ws/grid/terminals` text frames (`subscribed`, `stateChanged`, `terminalEvent`, `error`) + binary `TerminalRef` bytes, `grid ws list`/`grid mux panes`/`grid mux send`/`grid mux capture`/`grid daemon diagnose`, and MCP results contain zero occurrences of `mux_id`/`muxId`, `terminal_id`/`terminalId`, `last_incarnation`, or `incarnation`.
3. **Explicit close isolation**: closing one terminal surface or tab (`CloseSurface` / `CloseTab` / `POST /api/grid/terminals/kill`) terminates ONLY that session; sibling terminals in the same tab, other tabs, and other workspaces keep their live shell PIDs and I/O intact, and the host `gmuxd` PID is unchanged. Also verify `POST /api/grid/workspaces/{wsId}/resources/{resId}/attach` returns `404` and `"detach"` is not supported.
4. **`gridd` restart continuity**: stop HTTP server #1 and start HTTP server #2 against the same disposable `XDG_STATE_HOME` (`state.db` + `<state>/grid/mux/`); verify the single host `gmuxd` PID and live terminal shell PIDs survive unchanged, reconciliation reports `live`, and a fresh `/ws/grid/terminals` client re-subscribes by public entity ID (`sfc_<ULID>`) and exchanges live I/O seamlessly.

## Affected Memory

- `hexokit/grid-store`: (modify) Replace per-workspace `mux_id` `MuxManager` with single lazy host `gmuxd` under `<state>/mux/`, move agent-state sidecars to `<state>/agent-state/<terminal_id>.json`, remove `CloseDetach`/`AttachResource`/`detached_resources`/`unattached_terminals`, enforce strict 1:1 `Surface` ↔ `Resource` bijection, and document private-storage vs. public-wire hiding of `terminal_id`/`last_incarnation`.
- `hexokit/hexomux-relay`: (modify) Update `SocketResolver` to single host socket (`<state>/mux/gmux.sock`), update `/ws/grid/terminals` topology to one lazy `gmux.Client` per WebSocket connection, and document public `target`-addressed subscribe/control frames + binary `TerminalRef` scrubbing.
- `hexokit/api-and-sockets`: (modify) Remove `/api/grid/workspaces/{wsId}/resources/{resId}/attach`, update `/api/grid/*` and `/ws/grid/terminals` contracts and `GmuxViewerRegistry` to address terminals solely by public Grid entity ID with zero `mux_id`/`terminal_id`/`incarnation` exposure.
- `hexokit/agent-messaging`: (modify) Update `grid mux` commands (`send`, `capture`, `await`, `kill`, `panes`) to drop `--mux`/`--expected-incarnation` and address/output public Grid entity IDs only.
- `hexokit/daemon-autostart`: (modify) Update `DiagnoseHost` and `grid daemon diagnose` to report single host `engine` and public terminal entity IDs without `mux_id`/`terminal_id`/`incarnation`.
- `hexokit/ui/grid-terminal`: (modify) Update `<GridTerminal>` and `GridTerminalMux` to subscribe by public `target` without `muxId`/`terminalId`/`incarnation`.
- `hexokit/ui/lenses-and-layout`: (modify) Remove Detached Resources tray, Unattached Terminals adoption UI, and Smart Close Detach vs. Terminate flow.

## Impact

- **Backend (`app/backend/`)**: `internal/gmux/resolver.go`, `internal/buildid/buildid.go`, `internal/gridstore/` (`daemon.go`, `schema.go`, `types.go`, `validate.go`, `store.go`, `reconcile.go`, `service.go`, `resolve.go`, `agentstate.go`, `plan_links.go`, `operator_bridge.go`, `import_tmux.go`, `import_legacy.go`), `internal/riff/grid.go`, `internal/gridclient/client.go`, `internal/daemon/autostart/diagnose.go`, `internal/mcp/policy.go`, `api/` (`router.go`, `grid_store.go`, `grid_terminals.go`, `grid_riff.go`, `gmux_ws.go`, `gmux_ws_sched.go`, `gmux_viewers.go`, `plans_view.go`), `cmd/grid/` (`grid.go`, `mux.go`, `mux_grid.go`, `agent_hook.go`, `tab_url.go`, `gig_context.go`, `plan.go`, `riff.go`, `daemon_supervise.go`), `cmd/gridd/main_test.go`.
- **Frontend (`app/frontend/`)**: `src/types/grid.ts`, `src/api/grid-client.ts`, `src/contexts/grid-workspace-context.tsx`, `src/lib/gmux/` (`types.ts`, `grid-mux.ts`, `grid-state.ts`), `src/components/grid-terminal/` (`grid-terminal.tsx`, `grid-terminal-harness.tsx`), `src/components/grid/` (`grid-workspace-page.tsx`, `grid-sidebar.tsx`, `grid-stack.tsx`, `grid-stage.tsx`, `grid-empty-states.tsx`, `grid-close-dialog.tsx`, `grid-status-bar.tsx`, `surfaces/grid-terminal-surface.tsx`, `surfaces/grid-surface-state-overlay.tsx`, `surfaces/grid-active-terminal.ts`), plus unit/E2E/demo tests.
- **Desktop & Scripts (`app/desktop/`, `scripts/`)**: `scripts/test-e2e.sh`, `scripts/demo.sh`, `scripts/run-check.test.mjs`, `app/frontend/tests/e2e/global-teardown.ts`, `app/desktop/tests/e2e/` (`_bundled-two-hosts.ts`, `bundled-navigation-resources.spec.ts`, `bundled-recovery-and-sync.spec.ts`, `bundled-ui-latency.mjs`).
- **Constitution & Standards**: Preserves Principles I (validated paths, `exec.CommandContext`), II (disposable daemon, sole SQLite writer), III (`shllai/gmux` over HMXP v1), VI (terminals survive `gridd` restarts via independent OS units), IX (uniform `GET`/`POST`), and X (ephemeral agent-hook sidecars). Note Constitution § PR Evidence & `code-quality.md` § Terminal Benchmark PR Contract (touching `internal/gmux*`, `api/gmux_*`, `grid-terminal`) apply when opening the PR.

## Open Questions

None — all requirements are fully specified by SHL-196 and the Grid Pages specs (`docs/specs/client-server.md`, `docs/specs/grid-pages/index.md`, `docs/specs/architecture.md`).

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Single host `gmuxd` uses `<state>/grid/mux/` directly with systemd unit `grid-mux.service` and launchd label `ai.shll.grid.mux` (plist under `<state>/grid/launchd/mux/`). | Directly specified by SHL-196 brief and `docs/specs/client-server.md`; matches existing `internal/buildid` naming convention. | S:90 R:85 A:95 D:90 |
| 2 | Confident | Host `gmuxd` always launches with manifest persistence enabled (no per-workspace `--no-manifest`). | One host engine serves both durable and ephemeral workspaces; ephemeral workspace deletion closes only its own terminals. | S:70 R:80 A:85 D:80 |
| 3 | Confident | `/ws/grid/terminals` and `/api/grid/terminals/*` address terminals via `target` accepting `sfc_<ULID>`, `res_<ULID>`, or `tab_<ULID>` (with frontend surfaces passing `sfc_<ULID>` until Part 3's `tab_<ULID>` collapse). | Directly prepares for Part 3's `tab_<ULID>` cutover with zero field rename while working cleanly with current multi-surface tabs. | S:80 R:70 A:85 D:80 |
| 4 | Certain | `terminal_id` and `last_incarnation` stay persisted privately in `state.db` (`workspaces.doc_json`) via internal storage encoding while public wire JSON omits `mux_id`, `terminal_id`, `last_incarnation`, and `incarnation` everywhere. | Required so `gridd` can reconnect and verify incarnations across restarts while guaranteeing zero public leakage. | S:90 R:80 A:95 D:85 |
| 5 | Confident | `/ws/grid/terminals` outbound binary frames scrub the 16-byte HMXP v1 `TerminalRef` header (`terminal_id = 0`, `incarnation = stream-local monotonic epoch`). | Prevents private `gmuxd` IDs from leaking in binary frames while preserving the frozen HMXP v1 TypeScript decoder and generation-reset logic. | S:60 R:80 A:85 D:70 |
| 6 | Confident | Retain closed-tab undo ring (`GET .../closed`, `POST .../reopen` spawning fresh terminals from `Spawn` spec, stripped of private IDs) while removing `CloseDetach`, `detached_resources`, `unattached_terminals`, and `/resources/{resId}/attach`. | Closed-tab reopen spawns fresh sessions rather than holding detached PTYs; removing detach/attach cleanly satisfies SHL-196 without regressing unrelated reopen behavior. | S:70 R:75 A:85 D:75 |
| 7 | Confident | Move ephemeral agent-state sidecars to `$XDG_STATE_HOME/grid/agent-state/<terminal_id>.json` (dropping the `<mux_id>` directory tier). | Host-unique `terminal_id` removes per-workspace `mux_id` parsing from `grid agent hook` cleanly under zero-shim cutover. | S:70 R:75 A:90 D:75 |
| 8 | Certain | `DeleteWorkspace` closes only that workspace's terminals and never stops the shared host `gmuxd`. | Required by SHL-196 invariant that sibling terminals and the host `gmuxd` survive; test cleanup uses `StopForTest` / `reap_gmuxd_under`. | S:90 R:85 A:95 D:90 |
| 9 | Confident | Local CLI self-targeting inside a Grid terminal resolves `GMUX_TERMINAL_ID` via read-only `state.db` to its public entity ID (`sfc_<ULID>`) before calling the Host HTTP API. | Matches existing `OpenDefaultReadOnlyStore` pattern in `tab_url.go`/`gig_context.go` and keeps `mux_id`/`terminal_id` off the HTTP wire. | S:70 R:75 A:85 D:75 |
| 10 | Confident | Replace `ReconciledWorkspace.Daemons` (map keyed by `mux_id`) with single `Engine *DaemonHealth` and replace `DiagnoseReport.Engines[]` with single host `Engine` (no `mux_id`). | Eliminates the last structural `mux_id` map key from HTTP and `grid daemon diagnose` JSON outputs. | S:75 R:75 A:85 D:75 |

10 assumptions (3 certain, 7 confident, 0 tentative, 0 unresolved).
