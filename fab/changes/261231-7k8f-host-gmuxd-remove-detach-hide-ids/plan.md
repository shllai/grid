# Plan: Single Lazy gmuxd per Host, Remove CloseDetach & Hide Engine/Terminal IDs

**Change**: 261231-7k8f-host-gmuxd-remove-detach-hide-ids
**Intake**: `intake.md`

## Requirements

### Engine Lifecycle: Single Lazy Host `gmuxd`

#### R1: Single Lazy, Independently Supervised Host `gmuxd`
`internal/gmux`, `internal/buildid`, and `internal/gridstore` SHALL manage at most ONE `gmuxd` engine per host rooted directly at `$XDG_STATE_HOME/grid/mux/` (`gmux.sock`, `manifest.json`, `gmuxd.pid`, `gmuxd.meta.json`, `gmuxd.log`, `gmuxd.start.lock`). Empty workspaces and non-terminal-only tabs (`webview`, `vscode`, `gui`) MUST start zero `gmuxd` processes. `MuxManager.EnsureRunning(ctx)` SHALL lazily spawn the single host `gmuxd` (`--state-dir <muxDir> --shards 2`, always persistent without `--no-manifest`) on first terminal creation under independent OS supervision: Linux `systemd-run --user --no-block --unit=grid-mux.service`, macOS state-home `launchd` job `ai.shll.grid.mux` at `<state>/launchd/mux/ai.shll.grid.mux.plist` (never under `~/Library/LaunchAgents`), or detached `SysProcAttr{Setsid: true}` fallback when no OS user manager is reachable or in isolated test rigs. `DeleteWorkspace` SHALL close only that workspace's terminals best-effort and SHALL NOT stop the shared host `gmuxd`.

- **GIVEN** a fresh disposable `XDG_STATE_HOME` with two workspaces and webview/vscode/gui tabs created
- **WHEN** `ReconcileHost` and `ReconcileWorkspace` run
- **THEN** zero `gmuxd` processes exist and neither `mux/gmux.sock` nor `mux/gmuxd.pid` is created
- **AND WHEN** a terminal tab is created in Workspace A and another terminal tab is created in Workspace B
- **THEN** exactly ONE `gmuxd` process is spawned at `<state>/grid/mux/gmux.sock` serving both workspaces with the same PID
- **AND WHEN** Workspace A is deleted
- **THEN** Workspace A's terminal closes while Workspace B's terminal and the host `gmuxd` remain alive with unchanged PIDs.

#### R2: Host-Scoped Agent-State Sidecars & Local Self-Resolution
`internal/gridstore/agentstate.go` SHALL store ephemeral Constitution §X agent-hook telemetry at `$XDG_STATE_HOME/grid/agent-state/<terminal_id>.json` without a `<mux_id>` directory tier. `Store.ResolveTerminalOwner(terminalID uint64)` SHALL locate the owning workspace, tab, and surface by `terminal_id` alone. Local CLI commands running inside a Grid terminal (`grid agent hook`, `grid tab url`, `grid gig-context`, `grid plan`, and self-targeted `grid mux` verbs) SHALL read `GMUX_TERMINAL_ID` (+ non-empty `GMUX_SOCKET`) without parsing a per-workspace `mux_id` path segment and resolve to public Grid entity IDs before calling the Host HTTP API.

- **GIVEN** a live terminal inside the single host `gmuxd` with `GMUX_SOCKET=<state>/grid/mux/gmux.sock` and `GMUX_TERMINAL_ID=7`
- **WHEN** `grid agent hook` fires and `grid tab url` / `grid gig-context` run
- **THEN** the sidecar writes atomically to `<state>/grid/agent-state/7.json`, `ReconcileWorkspace` joins the agent state onto the owning surface without exposing `terminal_id`/`incarnation`, and `grid tab url` resolves the canonical `/workspace/<slug>/<tab_id>` URL.

### Identity Boundary: Private Engine & Terminal IDs

#### R3: Strictly Private Engine & Terminal Identifiers in `gridd` / `state.db`
`mux_id`, `terminal_id`, `last_incarnation`, and `incarnation` MUST remain strictly private inside `gridd` and `state.db`. Public Go structs serialized to HTTP JSON (`HostDoc`, `WorkspaceSummary`, `WorkspaceDoc`, `TerminalResource`, `ReconciledHost`, `ReconciledHostWorkspace`, `ReconciledWorkspace`, `ReconciledTerminal`, `DaemonHealth`, `ViewerSummary`, `AgentStateSidecar`, `ClosedEntry`, `ResolvedTarget`) SHALL NOT serialize `mux_id`, `terminal_id`, `last_incarnation`, or `incarnation`. `internal/gridstore` SHALL persist `TerminalResource.TerminalID` and `TerminalResource.LastIncarnation` privately inside `state.db` (`workspaces.doc_json`) using internal storage encoding/decoding so `gridd` restarts preserve exact terminal bindings and incarnation verification without exposing those fields on public JSON. `ReconciledWorkspace` SHALL replace `daemons` (map keyed by `mux_id`) with a single host `engine *DaemonHealth` (omitting `mux_id`).

- **GIVEN** a workspace containing live, exited, restorable, and closed-history terminal entries
- **WHEN** any public `GET` or `POST` `/api/grid/*` endpoint returns JSON
- **THEN** the raw JSON response contains zero occurrences of `"mux_id"`, `"muxId"`, `"terminal_id"`, `"terminalId"`, `"last_incarnation"`, or `"incarnation"`
- **AND WHEN** `gridd` restarts against the same `state.db` and live host `gmuxd`
- **THEN** `ReconcileWorkspace` reconnects every terminal surface to its exact live PTY and reports `state: "live"`.

#### R4: Public Entity-Addressed `/ws/grid/terminals` Protocol & Viewer Accounting
`/ws/grid/terminals` SHALL address terminals strictly by public Grid entity `target` (`sfc_<ULID>`, `res_<ULID>`, or `tab_<ULID>`), opening at most one lazy `gmux.Client` Unix socket per WebSocket connection to the single host `gmuxd`. Subscribe requests (`{ op: "subscribe", id, target, ... }`), `subscribed` responses (`{ op: "subscribed", id, target, priority, effectiveMaxFps, isOwner }`), client input/resize/scrollback control frames, `stateChanged`, `terminalEvent`, and `error` frames SHALL omit `muxId`, `terminalId`, and `incarnation`. `gridWSConn` SHALL track each stream's private `(terminalID, incarnation)` server-side and pass it to `gmuxd` so stale-incarnation rejections still fail closed (`IncarnationMismatch`). Outbound binary frames (`GRID_SNAPSHOT`, `GRID_UPDATE`, `SCROLLBACK_PAGE`) SHALL scrub the 16-byte HMXP v1 `TerminalRef` prefix (`terminal_id = 0`, `incarnation = per-stream monotonic generation starting at 1`). `GmuxViewerRegistry` and `ViewerSummary` SHALL key and expose viewers by public `target_id` (`targetId`) with zero `muxId`/`terminalId`/`incarnation` fields.

- **GIVEN** a WebSocket client connected to `/ws/grid/terminals`
- **WHEN** it subscribes with `{ "op": "subscribe", "id": 1, "target": "sfc_01J..." }` and sends `inputText` and `resize` without `incarnation`
- **THEN** `subscribed`, `stateChanged`, `terminalEvent`, and binary `TerminalRef` headers leak zero private `mux_id`/`terminal_id`/`incarnation` values, `GmuxViewerRegistry.ViewersFor("sfc_01J...")` reports the viewer with `targetId: "sfc_01J..."`, and live terminal I/O succeeds
- **AND WHEN** the terminal respawns externally while an older stream sends input
- **THEN** the server rejects the stale stream with `{ "op": "error", "code": "IncarnationMismatch" }` without leaking numeric IDs.

#### R5: Public Entity-Addressed Terminal HTTP Endpoints, CLI & MCP Surface
`GET /api/grid/terminals`, `GET /api/grid/resolve`, `POST /api/grid/terminals/{send,capture,await,kill}`, `POST /api/grid/riff`, `internal/gridclient`, `cmd/grid` (`ws list`, `resolve`, `mux send|capture|await|kill|panes`, `riff`, `daemon diagnose`), `internal/daemon/autostart/diagnose.go`, and `internal/mcp` SHALL remove all `mux_id`, `terminal_id`, `incarnation`, `--mux`, and `--expected-incarnation` inputs, query params, flags, JSON fields, text columns, and error-message leaks. Terminal operations SHALL accept only public Grid entity targets (`sfc_<ULID>`, `res_<ULID>`, `tab_<ULID>`, or canonical Grid refs) and verify stored `last_incarnation` internally against `gmuxd` before delivery (returning `409 stale_target` with public entity ID on mismatch). `DiagnoseReport` SHALL report a single host `engine` (`DiagnoseEngineReport` without `mux_id`) and public terminal entity IDs (`workspace_slug`, `tab_id`, `surface_id`).

- **GIVEN** a running `gridd` with live terminals across two workspaces
- **WHEN** callers invoke `GET /api/grid/terminals`, `GET /api/grid/resolve`, `POST /api/grid/terminals/{send,capture,await,kill}`, `POST /api/grid/riff`, `grid ws list`, `grid mux panes`, `grid mux send`, `grid mux capture`, `grid daemon diagnose`, and MCP tools
- **THEN** all operations succeed using public Grid entity IDs, raw numeric terminal targets or `--mux`/`--expected-incarnation` are rejected, and zero responses/stdout contain `mux_id`, `terminal_id`, or `incarnation`.

### Close Semantics: Remove `CloseDetach` & Detach/Attach Surfaces

#### R6: Zero-Shim Removal of `CloseDetach`, `detached_resources`, `unattached_terminals`, and `/attach`
`CloseDetach`, `CloseMode`/`ParseCloseMode`, `CloseReq.Mode`, `AttachResourceReq`, `Service.AttachResource`, `POST /api/grid/workspaces/{wsId}/resources/{resId}/attach`, `ReconciledWorkspace.DetachedResources`, `ReconciledWorkspace.UnattachedTerminals`, `ReconciledResource`, and `TerminalUnattached` SHALL be removed outright. `ValidateWorkspace` SHALL enforce strict 1:1 bijection between `doc.Surfaces` and `doc.Resources` (rejecting orphaned/unattached resources). Explicit close (`CloseSurface`, `CloseTab`, `POST /api/grid/terminals/kill`) SHALL unconditionally terminate ONLY the closed terminal session(s) on the host `gmuxd` while preserving all sibling terminals and the host `gmuxd` process. Switching tabs/workspaces, moving surfaces (`MoveSurface`), disconnecting clients, quitting `Grid.app`, or restarting `gridd` SHALL preserve running terminals. Closed-tab reopen (`GET .../closed`, `POST .../reopen`) SHALL remain functional, spawning fresh terminals from saved `Spawn` specs without exposing private engine IDs.

- **GIVEN** a workspace with two live terminal surfaces in Tab A and one live terminal surface in Tab B
- **WHEN** `CloseSurface` closes one terminal in Tab A
- **THEN** only that terminal exits on `gmuxd`, the sibling terminal in Tab A, the terminal in Tab B, and the host `gmuxd` keep their live PIDs and I/O intact
- **AND WHEN** a caller sends `POST /api/grid/workspaces/{wsId}/resources/{resId}/attach`
- **THEN** the server responds `404 Not Found`.

#### R7: In-Tree Frontend & Desktop Consumer Cutover
`app/frontend/src/` SHALL remove all references to `mux_id`/`muxId`, `terminal_id`/`terminalId`, `last_incarnation`/`incarnation`, `detached_resources`, `unattached_terminals`, `attachResource`, Detached Resources trays, Unattached Terminal adoption UI, and Detach vs. Terminate close choices. `GridTerminalMux`, `<GridTerminal>`, `GridTerminalSurface`, `grid-active-terminal.ts`, and `/__grid-terminal` harness SHALL subscribe and address terminals strictly by public `target` (`sfc_<ULID>` / `tab_<ULID>`) and use `data-target`/`data-surface-id` attributes. `GridStatusBar` SHALL render single host engine health from `workspaceData.engine`.

- **GIVEN** the updated frontend built with `tsc --noEmit && vite build` and tested with Vitest
- **WHEN** users view workspaces, stream terminals, move surfaces across tabs, close terminals, and respawn exited terminals
- **THEN** all UI components operate cleanly using public entity IDs with zero references to `mux_id`/`terminal_id`/`incarnation`/`detached_resources`/`attachResource`, and `just test-frontend` passes.

### Verification & Teardown Hygiene

#### R8: Disposable Fixture Hygiene & E2E/Demo Teardown
`scripts/test-e2e.sh`, `scripts/demo.sh`, `app/frontend/tests/e2e/global-teardown.ts`, `scripts/run-check.test.mjs`, and all web/desktop E2E & demo specs (`grid-workspace.spec.ts`, `grid-terminal.spec.ts`, `grid-sidebar.spec.ts`, `grid-workspace.demo.ts`, `grid-terminal-renderer.demo.ts`, `_bundled-two-hosts.ts`, `bundled-navigation-resources.spec.ts`, `bundled-recovery-and-sync.spec.ts`, `bundled-ui-latency.mjs`, etc.) SHALL reap/inspect `<state>/grid/mux/gmuxd.pid` directly, use public entity IDs and single host `engine` fixtures, and operate exclusively on disposable `XDG_STATE_HOME` directories without touching live user data or live terminals.

- **GIVEN** an isolated E2E/demo run spawning the single host `gmuxd` under `$E2E_STATE_HOME/grid/mux/`
- **WHEN** cleanup (`reap_gmuxd_under` / `reapGmuxdDir`) runs on exit
- **THEN** the detached host `gmuxd` PID is terminated cleanly and zero `gmuxd` processes linger.

#### R9: Go `-race` Completion Verification Suite
Go tests (run via `just test-backend-race`) on disposable `XDG_STATE_HOME` fixtures MUST prove:
1. Lazy single host `gmuxd` (zero processes until first terminal; one shared `gmuxd` PID across multiple tabs and workspaces).
2. Zero `mux_id`/`terminal_id`/`incarnation` leakage across HTTP responses, `/ws/grid/terminals` text & binary frames, viewer accounting, CLI outputs, and MCP results.
3. Explicit terminal close terminates ONLY that session while sibling terminals and the host `gmuxd` survive, and `/resources/{resId}/attach` is absent (`404`).
4. `gridd` server restart continuity preserves the single host `gmuxd` PID, live terminal shell PIDs, live reconciliation, and fresh `/ws/grid/terminals` re-subscription by public entity ID.

- **GIVEN** `just test-backend-race`, `just lint`, `just build`, `just test-frontend`, and targeted E2E/demo checks
- **WHEN** executed on the isolated worktree rig
- **THEN** all checks pass with zero race conditions and zero leaked `gmuxd` processes.

### Non-Goals

- Collapsing `Workspace`/`Page`/`Tab`/`Surface`/`Resource` entities into `One Workspace per host + pg_/tab_` — owned by Parts 2–3 of SHL-185.
- Active-work close confirmation dialog UX ("Cancel" vs. "Terminate" naming running agent/command) — owned by SHL-186.
- Migrating or resetting live user `$XDG_STATE_HOME/grid/` stores or stopping live user terminals — explicitly forbidden by SHL-196.

### Design Decisions

#### Single Host `gmuxd` State Directory (`$XDG_STATE_HOME/grid/mux/`) with Always-Persistent Manifest
**Decision**: Run one lazy, independently supervised `gmuxd` per host directly in `$XDG_STATE_HOME/grid/mux/` (`grid-mux.service` / `ai.shll.grid.mux` / `Setsid` fallback) with manifest persistence always enabled (`--shards 2`, no `--no-manifest`), and never stop it on `DeleteWorkspace`.
**Why**: Eliminates per-workspace daemon proliferation and cross-engine move complexity required for Grid Pages while keeping empty/non-terminal hosts at zero engine processes and ensuring sibling workspaces and terminals survive workspace deletion and `gridd` restarts.
**Rejected**: Per-workspace `mux_id` daemons (blocks unified host Workspace/Page model) or passing `--no-manifest` when the first workspace is ephemeral (would disable manifest durability for later durable workspaces sharing the host engine).
*Introduced by*: 261231-7k8f-host-gmuxd-remove-detach-hide-ids

#### Storage-Private `TerminalResource` Engine Fields vs. Public Wire JSON
**Decision**: Keep `TerminalID` and `LastIncarnation` persisted inside `state.db` (`workspaces.doc_json`) via `internal/gridstore`'s private storage codec while marking public wire serialization free of `mux_id`, `terminal_id`, `last_incarnation`, and `incarnation`, and scrubbing the 16-byte HMXP v1 `TerminalRef` prefix on `/ws/grid/terminals` outbound binary frames (`terminal_id = 0`, `incarnation = per-stream monotonic generation`).
**Why**: Makes leakage of private engine IDs structurally impossible across every HTTP endpoint, WebSocket frame, CLI output, and MCP receipt while preserving `gridd` restart reconciliation, server-side incarnation verification, and frozen HMXP v1 binary frame decoding.
**Rejected**: Ad-hoc field stripping in individual handlers (error-prone as new endpoints serialize `WorkspaceDoc`) or keeping `terminalId`/`incarnation` on `/ws/grid/terminals` control frames (leaks engine slots to clients).
*Introduced by*: 261231-7k8f-host-gmuxd-remove-detach-hide-ids

### Deprecated Requirements

#### Per-Workspace `mux_id` `gmuxd` Daemons (`<state>/mux/<mux_id>/`)
**Reason**: Superseded by Grid Pages' single lazy host `gmuxd` model (`docs/specs/client-server.md`, SHL-196).
**Migration**: Single host `gmuxd` at `<state>/grid/mux/` managed by `MuxManager` without `mux_id` parameters.

#### `CloseDetach`, `detached_resources`, `unattached_terminals`, and `POST /api/grid/workspaces/{wsId}/resources/{resId}/attach`
**Reason**: Superseded by Grid Pages' unified close model (`docs/specs/grid-pages/index.md` § What closes?, SHL-196).
**Migration**: Explicit close always terminates only that terminal session; switching, moving, disconnecting, quitting, or restarting `gridd` preserves live terminals without detach/attach.

#### Public `mux_id`, `terminal_id`, `incarnation`, `--mux`, and `--expected-incarnation` Surface
**Reason**: Engine identifiers are strictly private inside `gridd` / `state.db` to enable durable `tab_<ULID>` addressing (SHL-196).
**Migration**: Address all terminals via public Grid entity `target` (`sfc_<ULID>`, `res_<ULID>`, `tab_<ULID>`) with server-side incarnation validation.

## Tasks

### Phase 1: Setup & Core Engine Identity

- [x] T001 Update `app/backend/internal/buildid/buildid.go` (and `buildid_test.go`) and `app/backend/internal/gmux/resolver.go` (and `resolver_test.go`) to replace per-`mux_id` unit prefixes and `SocketResolver(muxID)` with single host `gmuxd` unit/label constants (`grid-mux.service`, `ai.shll.grid.mux`) and host socket resolution (`<state>/mux/gmux.sock` / `<BaseDir>/gmux.sock`) <!-- R1 -->
- [x] T002 Update `app/backend/internal/gridstore/daemon.go` (and `daemon_agentstate_test.go`, `daemon_supervision_test.go`) so `MuxManager` manages a single lazy host `gmuxd` at `<state>/mux/` with independent OS supervision (`systemd-run --user`, state-home `launchd`, `Setsid` fallback), always-persistent manifest (no `--no-manifest`), and host-scoped `EnsureRunning(ctx)`, `DialExisting(ctx)`, `IsSocketPresent()`, `Stop()`, `StopForTest()` <!-- R1 --> <!-- rework: isIsolatedTestRig() must detect overridden disposable XDG_STATE_HOME so parallel CI E2E rigs and local isolated tests never collide on systemd grid-mux.service -->
- [x] T003 [P] Update `app/backend/internal/gridstore/agentstate.go` (and tests) to store ephemeral sidecars at `<state>/agent-state/<terminal_id>.json` without `<mux_id>` directory nesting and hide `terminal_id`/`incarnation` from public JSON serialization <!-- R2 -->

### Phase 2: Core Store, Reconciliation & Close Semantics

- [x] T004 Update `app/backend/internal/gridstore/schema.go`, `types.go`, `validate.go`, `store.go`, `import_legacy.go`, `import_tmux.go`, `resolve.go`, `plan_links.go`, and `operator_bridge.go`: remove `MuxID` from public structs, remove `CloseDetach`/`CloseMode`/`TerminalUnattached`, enforce strict 1:1 `Surface` ↔ `Resource` bijection in `ValidateWorkspace`, implement private `state.db` persistence for `TerminalResource.TerminalID` and `LastIncarnation` with `json:"-"` on public wire structs, and update `ResolveTerminalOwner(terminalID)` <!-- R2, R3, R6 -->
- [x] T005 Update `app/backend/internal/gridstore/reconcile.go` and `service.go` (plus `internal/riff/grid.go`): replace `Daemons map[string]DaemonHealth` with single `Engine *DaemonHealth` (no `mux_id`), remove `DetachedResources`/`UnattachedTerminals`/`ReconciledResource`/`AttachResource`, make `CloseSurface` and `CloseTab` unconditionally terminate only the closed terminal(s), keep the host `gmuxd` alive in `DeleteWorkspace`, update `ViewerSummary`/`ViewerLookup` to key by public `targetID` without engine IDs, and remove `MuxID`/`TerminalIDs` from `riff.GridResult` <!-- R1, R3, R5, R6 -->

### Phase 3: Backend HTTP API, WebSocket Relay, CLI, Diagnostics & MCP

- [x] T006 Update `app/backend/api/gmux_viewers.go`, `app/backend/api/gmux_ws.go`, and `app/backend/api/gmux_ws_sched.go`: switch `/ws/grid/terminals` to a single lazy host `gmux.Client` per WebSocket connection, address `subscribe`/`subscribed` strictly by public `target` (`sfc_`/`res_`/`tab_`), drop `muxId`/`terminalId`/`incarnation` from all JSON control/push frames with server-side incarnation enforcement, scrub the 16-byte `TerminalRef` header on outbound binary frames, and key `GmuxViewerRegistry` by `(clientID, targetID)` <!-- R4 -->
- [x] T007 Update `app/backend/api/router.go`, `app/backend/api/grid_store.go`, `app/backend/api/grid_terminals.go`, `app/backend/api/grid_riff.go`, `app/backend/api/plans_view.go`, and `app/backend/internal/gridclient/client.go`: remove `/api/grid/workspaces/{wsId}/resources/{resId}/attach`, remove `mux_id`/`terminal_id`/`incarnation`/`expected_incarnation` from all `/api/grid/*` requests, responses, and error strings, and address `/api/grid/terminals*` strictly by public Grid entity `target` with internal incarnation verification <!-- R3, R5, R6 -->
- [x] T008 Update `app/backend/internal/daemon/autostart/diagnose.go` and `app/backend/cmd/grid/` (`grid.go`, `mux.go`, `mux_grid.go`, `agent_hook.go`, `tab_url.go`, `gig_context.go`, `plan.go`, `riff.go`, `daemon_supervise.go`) plus audit `app/backend/internal/mcp/policy.go`: drop `--mux`/`--expected-incarnation`, switch `grid ws list`/`grid mux panes`/`grid mux capture`/`grid mux send`/`grid riff`/`grid daemon diagnose` to public entity IDs and single host `engine`, and resolve local `GMUX_TERMINAL_ID` self-targeting via read-only `state.db` <!-- R2, R5, R6 --> <!-- rework: remove residual 'grid mux --mux' in host_dispatch.go:123, fix cli-host-api.demo:20 'grid mux panes --workspace demo-ws' unknown flag, extract shared resolveCurrentGridWorkspaceSlug() helper -->
- [x] T009 Update existing Go tests across `app/backend/internal/gridstore/`, `app/backend/internal/riff/`, `app/backend/internal/gridclient/`, `app/backend/internal/daemon/autostart/`, `app/backend/api/`, `app/backend/cmd/grid/`, and `app/backend/cmd/gridd/` and add the SHL-196 completion test suite proving lazy single host `gmuxd`, zero `mux_id`/`terminal_id`/`incarnation` leakage across HTTP/WS/CLI/MCP, isolated explicit terminal close, and `gridd` restart continuity under `just test-backend-race` <!-- R1, R3, R4, R5, R6, R9 --> <!-- rework: add unit test for isIsolatedTestRig() with overridden XDG_STATE_HOME, harden TestGridWS_SlowClientBoundsAndHealthySibling against parallel -race load, clean up snapshotActiveStream/wire.go -->

### Phase 4: Frontend, Desktop & Teardown Scripts

- [x] T010 Update `app/frontend/src/types/grid.ts`, `app/frontend/src/api/grid-client.ts`, `app/frontend/src/contexts/grid-workspace-context.tsx`, `app/frontend/src/lib/gmux/types.ts`, `app/frontend/src/lib/gmux/grid-mux.ts`, and `app/frontend/src/lib/gmux/grid-state.ts` to remove `mux_id`/`terminal_id`/`incarnation`/`detached_resources`/`unattached_terminals`/`attachResource`, replace `daemons` with single host `engine`, and address WS streams strictly by public `target` <!-- R4, R6, R7 -->
- [x] T011 Update `app/frontend/src/components/grid-terminal/` (`grid-terminal.tsx`, `grid-terminal-harness.tsx`) and `app/frontend/src/components/grid/` (`grid-workspace-page.tsx`, `grid-sidebar.tsx`, `grid-stack.tsx`, `grid-stage.tsx`, `grid-empty-states.tsx`, `grid-close-dialog.tsx`, `grid-status-bar.tsx`, `surfaces/grid-terminal-surface.tsx`, `surfaces/grid-surface-state-overlay.tsx`, `surfaces/grid-active-terminal.ts`) to remove all detach/attach/unattached UI and private ID props/attributes and wire public `target` + `workspaceData.engine` <!-- R6, R7 --> <!-- rework: clear lastResizeSentRef.current in onSubscribed/disconnect in grid-terminal.tsx and remove unused _resource param in grid-stack.tsx -->
- [x] T012 Update frontend Vitest unit tests (`app/frontend/src/**/*.test.ts(x)`), Playwright E2E/demo specs (`app/frontend/tests/`), and desktop E2E specs (`app/desktop/tests/e2e/`) to use single host `engine`, public entity targets, and terminate-only close semantics <!-- R7, R8 -->
- [x] T013 [P] Update `gmuxd` teardown scripts (`scripts/test-e2e.sh`, `scripts/demo.sh`, `app/frontend/tests/e2e/global-teardown.ts`, `scripts/run-check.test.mjs`) to reap `<state>/grid/mux/gmuxd.pid` directly (no leaked host `gmuxd` processes after isolated runs) <!-- R8 --> <!-- rework: export GRID_MUX_SPAWN_MODE=direct in isolated E2E/demo rig launches for defense-in-depth -->

### Phase 5: Qualification

- [x] T014 Run `just lint`, `just build`, `just test-backend-race`, `just test-frontend`, `just test-demo`, and targeted E2E verification (`grid-workspace`, `grid-terminal`, `grid-sidebar`) on the isolated worktree rig and confirm zero regressions <!-- R9 --> <!-- rework: re-verify including grid-sidebar, grid-surface-polish, grid-ui-craft, and cli-host-api demo -->

## Execution Order

- T001 blocks T002; T002 and T003 block T004–T005.
- T004–T005 block T006–T008; T006–T008 block T009.
- T010 blocks T011; T011 blocks T012. T013 can run in parallel with T010–T012.
- T014 runs after all implementation and test updates pass.

## Acceptance

### Functional Completeness

- [x] A-001 R1: `MuxManager` runs at most ONE host `gmuxd` at `$XDG_STATE_HOME/grid/mux/` via independent OS supervision (`grid-mux.service` / `ai.shll.grid.mux` / `Setsid`), starting zero processes for empty workspaces and non-terminal tabs, using persistent manifest mode, and keeping the host `gmuxd` alive across `DeleteWorkspace`
- [x] A-002 R2: Agent-state sidecars persist at `<state>/agent-state/<terminal_id>.json`, `Store.ResolveTerminalOwner(terminalID)` resolves without `mux_id`, and `agent_hook`/`tab_url`/`gig_context`/`plan` work with single-host `GMUX_SOCKET`
- [x] A-003 R3: `state.db` privately persists `terminal_id` and `last_incarnation` across `gridd` restarts while public `gridstore` JSON types and `/api/grid/*` responses expose zero `mux_id`, `terminal_id`, `last_incarnation`, or `incarnation` fields and report single host `engine`
- [x] A-004 R4: `/ws/grid/terminals` opens at most one host `gmux.Client` per WebSocket connection, addresses streams solely by public `target` (`sfc_`/`res_`/`tab_`), omits engine IDs from all JSON control/push frames, scrubs 16-byte `TerminalRef` on binary frames, enforces incarnation safety server-side, and keys `GmuxViewerRegistry` by `(clientID, targetID)`
- [x] A-005 R5: All `/api/grid/terminals*`, `/api/grid/resolve`, `/api/grid/riff`, `gridclient`, `grid` CLI verbs (`ws list`, `resolve`, `mux *`, `riff`, `daemon diagnose`), `DiagnoseHost`, and MCP tools address terminals by public Grid entity ID and leak zero `mux_id`/`terminal_id`/`incarnation` values
- [x] A-006 R7: In-tree frontend (`app/frontend/src/`) compiles cleanly and drives terminals and workspace state via public `target` and single host `engine` with zero detach/attach/private-ID UI or client code

### Behavioral Correctness

- [x] A-007 R6: Explicit terminal close (`CloseSurface`, `CloseTab`, `POST /api/grid/terminals/kill`) terminates ONLY the closed session while sibling terminals (same tab, other tabs, other workspaces) and the host `gmuxd` survive unchanged
- [x] A-008 R6: Switching tabs/workspaces, moving surfaces (`MoveSurface`), disconnecting WS clients, quitting `Grid.app`, or restarting `gridd` preserves running terminals intact with unchanged shell PIDs

### Removal Verification

- [x] A-009 R6: `CloseDetach`, `CloseMode`/`ParseCloseMode`, `AttachResource`, `POST /api/grid/workspaces/{wsId}/resources/{resId}/attach`, `detached_resources`, `unattached_terminals`, `ReconciledResource`, `TerminalUnattached`, `--mux`, and `--expected-incarnation` are completely removed across backend, CLI, MCP, and frontend (no shims or dead code)
- [x] A-010 R1: Per-workspace `<state>/mux/<mux_id>/` daemon spawning and `ReconciledWorkspace.Daemons` map are completely removed

### Scenario Coverage

- [x] A-011 R9: Go `-race` tests prove lazy single host `gmuxd` (0 processes before first terminal, 1 shared PID across multiple workspaces/tabs)
- [x] A-012 R9: Go `-race` tests prove zero `mux_id`/`muxId`/`terminal_id`/`terminalId`/`last_incarnation`/`incarnation` leakage across HTTP responses, `/ws/grid/terminals` text & binary frames, viewer accounting, CLI outputs, and MCP results
- [x] A-013 R9: Go `-race` tests prove explicit close terminates only the targeted session while siblings and host `gmuxd` survive, and prove `gridd` restart continuity with fresh `/ws/grid/terminals` re-subscription by public entity ID
- [x] A-014 R8: Teardown scripts (`scripts/test-e2e.sh`, `scripts/demo.sh`, `global-teardown.ts`) reap `<state>/grid/mux/gmuxd.pid` cleanly and all tests use disposable `XDG_STATE_HOME` fixtures without touching live user state

### Edge Cases & Error Handling

- [x] A-015 R4: External terminal respawn causes existing `/ws/grid/terminals` stream input/resize to fail closed with `IncarnationMismatch` without exposing numeric incarnation values; stale HTTP terminal targets fail closed with `409 stale_target` without leaking private IDs
- [x] A-016 R6: `ValidateWorkspace` rejects orphaned/unattached resources (strict 1:1 `Surface` ↔ `Resource` bijection) and `POST /api/grid/workspaces/{wsId}/resources/{resId}/attach` returns `404`
- [x] A-017 R5: Passing raw numeric terminal IDs or invalid targets to `/api/grid/terminals/*` or `/ws/grid/terminals` fails closed with `400` / stream `error`

### Code Quality

- [x] A-018 Pattern consistency: New and modified Go and TypeScript code follows existing package conventions, named closed-set enums with `//exhaustive:enforce` (no raw conversions), and type narrowing over `as` casts
- [x] A-019 No unnecessary duplication: Shared resolution, sanitization, and teardown helpers are reused rather than duplicated across handlers and tests
- [x] A-020 Subprocess & timeout safety: Every `exec.CommandContext` call uses an explicit argument slice and bounded timeout — zero shell strings (Constitution §I)
- [x] A-021 Disposable daemon & sole writer: `gridd` remains the sole SQLite writer (`state.db` WAL + `FULL`), writes are durable before acknowledgement, and `just lint`, `just build`, `just test-backend-race`, and `just test-frontend` pass cleanly

### Security

- [x] A-022 R1: `MuxManager` validates binary/state/log paths and deterministic systemd/launchd unit names before invoking `systemd-run`/`systemctl`/`launchctl` (never trusting tampered `gmuxd.meta.json` unit strings)

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/backend/internal/gridstore/sqlite.go:42` (`workspaces.mux_id TEXT NOT NULL` column) — always written as `''` and never read back; kept only for Schema v2 DDL compatibility and removable when Schema v3 replaces the `workspaces` table in SHL-185 Parts 2–3.
- `app/desktop/src/local-daemon.ts:383-396` (`report.engines` legacy array branch in `parseSuperviseDiagnose`) — `autostart.DiagnoseReport` now always emits singular `engine`; removable once older `grid` binaries are out of support.
- `scripts/test-e2e.sh:217`, `scripts/demo.sh:595`, `app/frontend/tests/e2e/global-teardown.ts:32-43`, `app/desktop/tests/e2e/_bundled-two-hosts.ts:235-242`, `app/desktop/tests/e2e/bundled-ui-latency.mjs:321-335` (nested `mux/*/gmuxd.pid` and `hexokit/mux` sweep loops) — redundant once no pre-cutover worktrees or `--before` runs spawn per-workspace `mux/<mux_id>/` daemons.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Single host `gmuxd` uses `<state>/grid/mux/` directly with systemd unit `grid-mux.service` and launchd label `ai.shll.grid.mux` (plist under `<state>/grid/launchd/mux/`). | Specified by SHL-196 brief and `docs/specs/client-server.md`; matches `internal/buildid` conventions. | S:90 R:85 A:95 D:90 |
| 2 | Confident | Host `gmuxd` always launches with manifest persistence enabled (no per-workspace `--no-manifest`). | One host engine serves both durable and ephemeral workspaces; workspace deletion closes only that workspace's terminals. | S:70 R:80 A:85 D:80 |
| 3 | Confident | `/ws/grid/terminals` and `/api/grid/terminals/*` address terminals via `target` accepting `sfc_<ULID>`, `res_<ULID>`, or `tab_<ULID>` (frontend surfaces pass `sfc_<ULID>`). | Prepares directly for Part 3's `tab_<ULID>` collapse with zero wire field rename. | S:80 R:70 A:85 D:80 |
| 4 | Certain | `terminal_id` and `last_incarnation` stay persisted privately in `state.db` (`workspaces.doc_json`) via `internal/gridstore`'s internal storage codec while public wire JSON omits all engine/terminal IDs. | Guarantees zero public ID leakage while preserving `gridd` restart reconciliation and incarnation checks. | S:90 R:80 A:95 D:85 |
| 5 | Confident | `/ws/grid/terminals` outbound binary frames scrub the 16-byte HMXP v1 `TerminalRef` header (`terminal_id = 0`, `incarnation = per-stream monotonic generation`). | Prevents private ID leakage even in binary frames while preserving frozen HMXP v1 codec compatibility. | S:60 R:80 A:85 D:70 |
| 6 | Confident | Retain closed-tab undo ring (`GET .../closed`, `POST .../reopen` spawning fresh terminals from `Spawn` spec, stripped of private IDs) while removing `CloseDetach`, `detached_resources`, `unattached_terminals`, and `/resources/{resId}/attach`. | Closed-tab reopen spawns fresh sessions rather than keeping detached PTYs alive. | S:70 R:75 A:85 D:75 |
| 7 | Confident | Move ephemeral agent-state sidecars to `$XDG_STATE_HOME/grid/agent-state/<terminal_id>.json`. | Host-unique `terminal_id` eliminates `<mux_id>` directory parsing under zero-shim cutover. | S:70 R:75 A:90 D:75 |
| 8 | Certain | `DeleteWorkspace` closes only that workspace's terminals and never stops the shared host `gmuxd`. | Required so sibling workspaces/terminals and the host `gmuxd` survive; teardown uses `StopForTest` / `reap_gmuxd_under`. | S:90 R:85 A:95 D:90 |
| 9 | Confident | Local CLI self-targeting resolves `GMUX_TERMINAL_ID` via read-only `state.db` to its public `sfc_<ULID>` before calling the Host HTTP API. | Matches existing `OpenDefaultReadOnlyStore` pattern and keeps private IDs off HTTP. | S:70 R:75 A:85 D:75 |
| 10 | Confident | Replace `ReconciledWorkspace.Daemons` map with single `Engine *DaemonHealth` and replace `DiagnoseReport.Engines[]` with single host `Engine`. | Removes the last structural `mux_id` map keys from HTTP and `grid daemon diagnose` outputs. | S:75 R:75 A:85 D:75 |

10 assumptions (3 certain, 7 confident, 0 tentative).
