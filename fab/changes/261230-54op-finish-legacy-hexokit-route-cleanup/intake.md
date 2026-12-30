# Intake: Verify and Finish Removing Legacy HexoKit Routes, Obsolete Tests, and Dead Code

**Change**: 261230-54op-finish-legacy-hexokit-route-cleanup
**Created**: 2026-12-30

## Origin

Initiated from Linear Plan Machine issue **SHL-163** (project *Grid Client–Server Architecture*, `70174c527c42`, authority `build`, merge mode `merge-auto`, base branch `main`, repo `shllai/grid`) via `/fab-new`.

> **Issue Brief: SHL-163 — Grid · Verify and finish removing legacy HexoKit routes, obsolete tests and dead code**
>
> Audit Grid for remaining HexoKit-only routes, handlers, UI paths, unreachable code, obsolete tests and unused fixtures. Check what SHL-129 already removed and coordinate with the route review in SHL-161. Remove remaining obsolete paths and port tests that still cover supported Grid behavior. Verify active routes and regression coverage, and document any legacy references intentionally retained.
>
> **Migration preparation**
>
> Work in `shllai/grid` on `main`. SHL-166 ported the SHL-129 cleanup in [Grid PR 2](https://github.com/shllai/grid/pull/2). Check what survived before deleting anything. Preserve active Grid, imported tmux, operator, browser and mobile behavior. Keep CI configuration, runner scripts and the plan DAG timeout investigation with SHL-154.
>
> In the PR and Result, identify deleted or ported specs, remaining intentional references and the measured test inventory. Provide the cleaned-up revision for SHL-154's shard comparison. Use the repository’s isolated test and evidence recipes. No changes to live services.

### Coordination Checked Against Plan Siblings

- **SHL-127** (`99729cb6`, `261229-6r0k-remove-legacy-tmux-ui-routes`): removed legacy `/$server` and `/$server/$window` frontend routes, `AppShell`/`ServerShell`, legacy tmux sidebar, and tmux-route-only E2E specs; made `/` pure Grid-native with conditional `Import from tmux` (`POST /api/grid/import-tmux`).
- **SHL-166 / SHL-129** (`404f39dd`, Grid PR #2, `261229-rh26-prune-tmux-ui-pure-gmux`): pruned 152 unreachable frontend legacy tmux UI/test files and `@xterm/addon-{search,progress}`, trimmed `TerminalClient` to Host Operator only, added `gmuxd`-primary / `tmux`-optional health & doctor diagnostics, and added `grid-pure-gmux` E2E and demo specs.
- **SHL-161** (*Backlog* — *Grid UI · Simplify internal views and evaluate a shared URL prefix*): owns future internal UI view consolidation and shared URL prefix evaluation. **SHL-163 MUST NOT invent a shared URL prefix or restructure active Grid UI routes** (`/`, `/workspace[/$workspace[/$tab]]`, `/grid*` redirects, `/plan/$id`, dev harnesses `/__controls` & `/__grid-terminal`, and `NotFoundPage` fallback).
- **SHL-154** (*In Progress* — *CI · Modernize Grid and gmux workflows and optimize Grid shards*): owns `.github/workflows/*`, runner/CI scripts under `scripts/`, and the `plan-dag.spec.ts` timeout / rig teardown investigation. **SHL-163 MUST NOT modify `.github/workflows/*`, CI/runner scripts, or `plan-dag.spec.ts` timeout logic**, and delivers the cleaned-up revision and measured test inventory as SHL-154's shard baseline.

## Why

Even after SHL-127 and SHL-166 (PR #2) removed legacy `/$server*` frontend routes and 152 unreachable frontend components, a full repository audit on `main` (`13196bab`) shows substantial HexoKit-only legacy surface still compiled, routed, tested, and maintained in `shllai/grid`:

1. **~45 unreachable legacy HexoKit-only HTTP routes & handlers remain mounted in `app/backend/api/router.go`**: legacy tmux workspace/session/window/layout/web-tab/closed-ring/recovery/keybindings/open-in-app/tmux-config/fork/chat-export HTTP endpoints have zero callers in the live Grid SPA, Electron desktop shell, `grid` CLI, MCP server, or `grid-code-bridge`. Leaving them mounted bloats the attack surface (Constitution I), server dependency surface, and Go test runtime (585 Go test files).
2. **65 dead exported functions in `app/frontend/src/api/client.ts` plus surviving dead frontend UI paths**: `api/client.ts` still exports 65 functions solely for removed tmux UI routes, keeping dead hooks (`use-open-targets.ts`, `use-create-group.ts`, `use-create-tab.ts`, `use-sessions-scope.ts`), dead contexts/slot fields (`zen-context.tsx`, `popout`/`popoutTitle`/`surfaceLayout`/`gui` fields in `top-bar-slot-context.tsx`), dead lib modules (`lib/layout-drop.ts`, `lib/layout-tree.ts`, `lib/gui-geometry.ts`, `lib/last-window-per-server.ts`, dead exports in `lib/surface-layout.ts`, `lib/palette/gui.ts`, `lib/window-view.ts`), and unreachable tmux group/tab submission branches in `NewSheetHost` and `WorkspaceLauncherOverlay` alive.
3. **Unused E2E fixtures & obsolete legacy demo specs**: `app/frontend/tests/e2e/` retains 7 dead helper files (`_gui-mock.ts`, `_gui.ts` with 0 references anywhere; `_codex-hook-replay.ts`, `_pinned-window-fit.ts`, `_pinned-window-fit.sh`, `_switch-network.ts`, `_web-tile.ts` referenced only by deleted-route legacy demos). Additionally, `app/frontend/tests/demo/` carries ~48 legacy tmux-route demo specs and `app/desktop/tests/demo/` carries ~15 legacy tmux-route demo specs that navigate to retired `/$server/$window` routes or `?pop=` popouts and cannot succeed on standalone Grid.
4. **Stale legacy stubs in surviving E2E specs & undocumented retained references**: Several surviving active E2E specs still stub removed endpoints (`/api/windows/*/select*`, `/api/hop/clone-workspace`), while intentionally retained compatibility paths (`GET /api/servers`, `GET /api/sessions`, `POST /api/grid/import-tmux`, `/ws/terminals` + operator routes for Host Operator, `/present/*`, `/code/*`, `/proxy/*`, `internal/tmux`, `internal/snapshot`, `internal/layoutspec`, `cmd/grid/*` CLI/MCP wrappers) lack a clear current-truth audit separating intentional retention from leftover dead code.

Cleaning up these remaining obsolete routes, handlers, frontend dead code, unused fixtures, and obsolete tests reduces maintenance and CI cost, hardens Grid's minimal route surface (Constitution IV), and gives SHL-154 a clean, measured test inventory for shard rebalancing.

## What Changes

### 1. Backend HTTP Route & Handler Audit and Removal (`app/backend/api/`)

Verify caller graphs across live `app/frontend/src/`, `app/desktop/src/`, `app/backend/cmd/`, `app/backend/internal/` (including MCP), and `app/code-bridge/src/`, then remove **only** confirmed zero-caller legacy HexoKit-only HTTP routes, handlers, `Server` fields/test seams, and their exclusively-route-scoped unit tests:

- **Remove dead legacy tmux session/server UI routes**:
  - `GET/POST /api/sessions/order` (`handleSessionOrderGet`, `handleSessionOrderPost`)
  - `POST /api/sessions` (`handleSessionCreate`)
  - `POST /api/sessions/{session}/{color,flair,agent-preset,kill,rename,sort-windows}` (`api/sortwindows.go`, `api/agent_preset.go`, and handler methods in `api/sessions.go`)
  - `POST /api/servers` (`handleServerCreate`), `POST /api/servers/{order,kill,protect,agent-preset,adopt}` (retain `GET /api/servers` for `/` `Import from tmux` and `POST /api/servers/wake` for `grid tab wake` CLI)
- **Remove dead legacy tmux window/layout/web-tab/closed-ring/code-window UI routes**:
  - `POST /api/sessions/{session}/windows` (`handleWindowCreate`)
  - `POST /api/windows/move-block` (`api/moveblock.go`)
  - `POST /api/windows/{windowId}/{kill,move,move-to-session,rename,fit,options,agent-preset,keys,select,select-pane,split,close-pane}`
  - `POST /api/windows/{windowId}/web` & `POST /api/windows/{windowId}/web/{n}/{remove,select,move}` (`api/windows_web.go`)
  - `POST /api/layout/borrow` & `POST /api/layout/return` (`api/layout_borrow.go`)
  - `GET /api/windows/closed` & `POST /api/windows/closed/{id}/{reopen,dismiss,resume}` (`api/closed.go`)
  - `POST /api/windows/{windowId}/fork` (`api/fork.go`) & `POST /api/windows/{windowId}/chat-export` (`api/chat_export.go`)
  - `GET /api/windows/{windowId}/code-workspace` (`api/codeworkspace.go`), `GET /api/windows/{windowId}/code-bridge` (`api/codebridge.go`), `POST /api/windows/{windowId}/code-open` (`api/codeopen.go`) — confirm zero callers in `app/code-bridge/src/` and `GridVscodeSurface` before deleting
- **Remove dead legacy HexoKit utility HTTP routes**:
  - `GET /api/keybindings` (`api/keybindings.go`)
  - `GET /api/recovery`, `POST /api/recovery/{restore,dismiss}` (`api/recovery.go`) — `internal/snapshot` and `grid mux snapshot` CLI remain intact
  - `POST /api/tmux/reload-config`, `POST /api/tmux/init-conf` (`api/tmux_config.go`)
  - `GET /api/open-apps`, `POST /api/open` (`api/open.go`) — `WtOps` / `internal/wt` remains intact for CLI/riff
  - `POST /api/status/refresh` (`api/status_refresh.go`)
  - `POST /api/hop/clone-workspace` (`handleHopCloneWorkspace` in `api/hop.go`) — Grid uses `useCloneHopWorkspace` via `/api/grid/workspaces` + `/api/grid/workspaces/{wsId}/tabs`
  - `POST /api/riff` (`handleRiffSpawn` in `api/riff.go`) and `GET /api/git/wt-targets` (`api/wt_targets.go`, `api/wt_options.go`) — keep `GET /api/riff/presets` (`handleRiffPresets`, actively used by `SettingsDialog` and `lib/agent-presets.ts`) and keep `internal/riff` for CLI/Plan Machine
- **Prune now-unused `TmuxOps` / `Server` fields & helpers** in `app/backend/api/router.go` (and mocks in `router_test.go`) whose only callers were the removed HTTP handlers.
- **Explicitly preserve all active Grid, imported-tmux, Host Operator, CLI, MCP, and surface routes**:
  - Pure Grid store & terminal relay: `/api/grid/*` (including `POST /api/grid/import-tmux`), `/ws/grid/terminals`
  - Core host, health, settings, updates, announcements, push, telemetry, PWA: `/api/health`, `/api/daemon/autostart`, `/api/settings*`, `/api/fab-config`, `/api/gig/*`, `/api/update*`, `/api/announcements/*`, `/api/restart`, `/api/code-server/restart`, `/api/push/*`, `/api/notify`, `/manifest.json`, `/generated-icons/*`, `/api/frame-check`
  - Plans, Linear auth, Tailscale, Hosts, hop, directories/worktrees, riff presets: `/api/plans*`, `/api/linear/auth/*`, `/api/tailscale/*`, `/api/hosts*`, `/api/hop/{repos,scan,add,clone,rm}`, `/api/directories`, `/api/worktrees`, `/api/riff/presets`
  - Host Operator, cron, browser shim, imported tmux & sibling surfaces: `GET /api/servers`, `POST /api/servers/wake`, `GET /api/sessions`, `POST /api/sessions/{session}/upload`, `POST /api/windows/{windowId}/send`, `POST /api/windows/{windowId}/operator-request`, `POST /api/operator-request`, `POST /api/windows/{windowId}/open-url`, `POST /api/operator/{start,wake}`, `GET/POST /api/operator/notes`, `GET /api/operator/activity`, `GET /api/operator/runs/{server}/{id}/{brief,log}`, `GET /api/cron`, `POST /api/cron/{create,delete,mute,pin,edit}`, `POST /api/preview-scope`, `/api/gui/{id}*`, `/ws/gui/{id}`, `/api/openai-mcp/*`, `/proxy/*`, `/present/*`, `/code/*`, `/ws/state`, `/ws/terminals`, `/ws/tunnel`, `/mcp`
  - All `app/backend/internal/*` packages used by `cmd/grid/` CLI, `internal/mcp/`, Host Operator, Plan Machine, or tmux import (`internal/tmux`, `internal/snapshot`, `internal/layoutspec`, `internal/riff`, `internal/wt`, `internal/codebridge`, `internal/codeworkspace`, etc.).

### 2. Frontend API Client & Remaining Dead UI/Code Pruning (`app/frontend/src/`)

- **Prune dead exports in `app/frontend/src/api/client.ts`** (~65+ unused functions + their dead request/response types and unit tests in `api/client.test.ts`), including:
  - Legacy session/server/window/layout/web-tab/closed-ring/recovery/keybindings/open-in-app/tmux-config/fork/chat-export/code-window/riff-spawn/wt-targets/hop-clone-workspace wrappers (`openInApp`, `getOpenApps`, `getSessions`, `createSession`, `setSessionOrder`, `renameSession`, `sortSessionWindows`, `killSession`, `createWindow`, `killWindow`, `renameWindow`, `selectWindow`, `listClosedWindows`, `reopenClosedWindow`, `dismissClosedWindow`, `resumeClosedWindow`, `moveWindow`, `moveWindowsBefore`, `moveWindowToSession`, `fitWindow`, `sendServerOperatorRequest`, `exportWindowChat`, `fetchCodeWorkspace`, `fetchCodeBridge`, `openFileInCode`, `launchGuiApp`, `resizeGui`, `splitWindow`, `closePane`, `setWindowOptions`, `borrowLayout`, `returnLayout`, `addWebTab`, `removeWebTab`, `selectWebTab`, `moveWebTab`, `selectPane`, `reloadTmuxConfig`, `initTmuxConf`, `refreshStatus`, `setWindow{Color,Marker,Role,Flair,Note,AgentPreset}`, `setSession{Color,Flair,AgentPreset}`, `setServer{AgentPreset,Protected,Order}`, `killServer`, `adoptServer`, `createServer`, `isExternalServer`, `getRecoveryOffers`, `restoreRecoveryServer`, `dismissRecoveryServer`, `getKeybindings`, `getServerColor`, `getAllServerColors`, `setServerColor`, `getAllServerFlairs`, `setServerFlair`, `getSSHHost`, `getInstanceName`, `spawnRiff`, `getWtTargets`, `forkWindow`, `cloneHopWorkspace`, `postTailscaleLogin`).
- **Remove unreachable hooks, contexts, libs, and legacy UI branches** (plus their colocated unit tests):
  - `hooks/use-open-targets.ts` (+ test) and remove `invalidateOpenContext` call in `components/settings-registry-seam.ts`
  - `hooks/use-create-group.ts` and `hooks/use-create-tab.ts` (+ tests); simplify `components/new-sheet-host.tsx` (and `new-sheet-host.test.tsx`) to Grid workspace creation only (every `openNewSheet` caller already passes `level: "workspace"`)
  - `components/workspace-launcher-overlay.tsx`: remove dead fallback calling legacy tmux `cloneHopWorkspace` directly (always delegate through `onCloneWorkspace` / Grid workspace creation)
  - `hooks/use-sessions-scope.ts` (+ test if orphaned), `lib/layout-drop.ts` (+ test), `lib/gui-geometry.ts` (+ test), `lib/last-window-per-server.ts` (+ test, after updating `lib/palette/mru.ts` / `new-sheet-host.tsx` if any caller remains)
  - `contexts/zen-context.tsx` (if zero writers remain after `lib/palette/zen.ts` deletion in SHL-166) and dead `popout`/`popoutTitle`/`surfaceLayout`/`gui` slot members in `contexts/top-bar-slot-context.tsx` (plus dead `useRegisterTopBarPopout`/`useRegisterTopBarPopoutTitle` and `canShellPopout`/`shellPopout` in `lib/shell.ts` if unreferenced)
  - Audit and prune dead exports in `lib/surface-layout.ts`, `lib/layout-tree.ts`, `lib/palette/gui.ts`, `lib/window-view.ts`, `lib/code-boot-rescue.ts`, `lib/agent-presets.ts`, `contexts/focused-pane-context.tsx`, and `contexts/optimistic-context.tsx` where zero live callers remain; keep every symbol still consumed by Grid workspaces, `GridSidebar`, `GridTerminalSurface`, `GridVscodeSurface`, `GridGuiSurface`, `ComposeStrip`, `QuakeTerminal`, `PlanPage`, `PlanOperatorPane`, or `SettingsDialog`.
- **Verify active frontend routes** (`app/frontend/src/router.tsx`): confirm `/`, `/workspace[/$workspace[/$tab]]`, `/grid*` redirects, `/plan/$id`, dev-only `/__controls` & `/__grid-terminal`, and `NotFoundPage` (`/$`) match Constitution IV and leave active route paths intact for `SHL-161`.

### 3. Desktop Shell Audit (`app/desktop/`)

- Audit `app/desktop/src/` for unreachable HexoKit-only handlers, dead preload APIs, or broken tmux-only probes:
  - Inspect `app/desktop/src/local-daemon.ts` / `main.ts` `fetchSessionCount` (`GET /api/sessions`) — preserve graceful degradation (and consider/document whether `/api/grid/host` workspace count or `/api/sessions` is retained).
  - Inspect `app/desktop/src/popout.ts` and `shell:popout` IPC — either remove if confirmed completely unreachable with zero Grid popout plan, or explicitly document as intentionally retained desktop shell infrastructure if kept for upcoming Grid popout parity (avoid breaking `web-views.ts` adoption or existing desktop unit tests).
  - Verify all 8 active desktop E2E specs (`app-zoom`, `dead-host-recovery`, `grid-channel-isolation`, `grid-pure-gmux`, `host-cycle`, `hosts-yaml-sync`, `strip-no-shift`, `web-proxy`) and all 23 desktop unit test suites pass cleanly.

### 4. Test Suite, Unused Fixtures & Demo Spec Cleanup + Porting

- **Remove unused E2E fixtures/helpers in `app/frontend/tests/e2e/`**:
  - Zero-reference helpers: `_gui-mock.ts`, `_gui.ts`.
  - Helpers referenced exclusively by obsolete deleted-route legacy demos (once those demos are removed): `_codex-hook-replay.ts`, `_pinned-window-fit.ts`, `_pinned-window-fit.sh`, `_switch-network.ts`, `_web-tile.ts`.
- **Audit & clean surviving active web E2E specs (`app/frontend/tests/e2e/*.spec.ts`, 36 specs)**:
  - Remove stale legacy route mocks (e.g., `/api/windows/*/select*` or `/api/hop/clone-workspace` in `workspace-launcher.spec.ts` and mocks of deleted endpoints in any surviving spec) without altering `plan-dag.spec.ts` timeout behavior (owned by `SHL-154`).
  - Confirm every surviving spec covers active Grid, imported-tmux, Host Operator, present-viewer, settings, plans, desktop, browser, or mobile behavior; port any test still valuable for Grid that currently depends on a deleted endpoint.
- **Audit & remove obsolete legacy demo specs**:
  - `app/frontend/tests/demo/`: delete the ~48 legacy tmux-route `.demo.ts` specs targeting retired `/$server/$window` routes (and unused demo helpers such as `_fork-demo.ts` / `_web-slot-page.ts` if unreferenced), preserving all Grid demos (`grid-*.demo.ts`), Plan demos, Settings/Hosts/Linear/Telemetry/Announcements/Operator demos that run on active Grid routes.
  - `app/desktop/tests/demo/`: delete obsolete tmux-route / retired-popout `.demo.ts` specs targeting removed `/$server/$window` routes, preserving active Grid/desktop shell demos (`grid-pure-gmux.demo.ts`, `grid-surface-polish.demo.ts`, `dead-host-recovery.demo.ts`, `host-cycle-accelerators.demo.ts`, `desktop-hosts-yaml.demo.ts`, `settings-*.demo.ts`, etc.).
  - `app/backend/tests/demo/`: audit `.demo` transcripts; remove only those asserting retired HTTP endpoints or retired CLI behaviors, retaining active `grid` CLI demos.
  - Document `app/frontend/tests/bench/terminal-bench.spec.ts` status clearly (it targets retired tmux routes; do not modify `scripts/bench-terminal.sh` per `SHL-154` boundary, or note explicitly if deferred).
- **Produce the measured test inventory & cleanup report** (before vs. after counts across Go test files/packages, frontend unit tests, web E2E specs + test cases, E2E helpers, desktop unit/E2E specs, and demo specs; deleted specs, ported specs, and intentionally retained legacy references) for the PR body, `xk plan result SHL-163`, and `SHL-154`'s shard comparison.

### 5. Obsolete Stock-Tmux Compatibility Retirement (User-Approved Scope Update)

Grid's target is tmux-free with `gmux`-backed workspaces. Retire obsolete stock-tmux compatibility while preserving every live dependency that still requires tmux until `gridd` / separate migrations land:

- **`.github/workflows/ci.yml`** (reconciled with `SHL-154` PR #6): remove the dedicated `backend-stock-tmux` job (`Backend (stock tmux compat)`) and remove `backend-stock-tmux` from `ci-gate` (`needs`, `echo`, and failure check), preserving `if: ${{ always() }}` and all 6 surviving required jobs (`backend-test`, `backend-checks`, `frontend`, `e2e`, `code-bridge`, `desktop`).
- **Dead stock-tmux CI-lane fallback & opt-out cleanup**:
  - `app/backend/internal/tmuxctl/integration_test.go`: simplify `mustEnforceCustomCapabilities()` to `os.Getenv("CI") == "true"` (dropping the obsolete `GRID_TEST_STOCK_TMUX` CI-compat bypass and its `"CI stock compat lane"` test case).
  - `scripts/test-backend.sh` and `scripts/test-backend-race.sh` (untouched by `SHL-154` PR #6): remove the obsolete `GRID_TEST_STOCK_TMUX` opt-out (preserving `GRID_TEST_STOCK_GMUX`, and leaving `scripts/test-e2e.sh` / `scripts/demo.sh` / `scripts/test-demo.sh` / `scripts/bench-terminal.sh` untouched for `SHL-154` and `test-demo.sh`'s fake-shim fixture).
  - `app/backend/tests/demo/`: remove obsolete stock-tmux fork-drift demos (`doctor-tmux-fork-drift.demo`, `upgrade-tmux-doctor-warn.demo`, `retire-tmux-shim.demo`) that invoke `hexokit`/`xk` solely to exercise retired stock-tmux upgrade/shim paths.
  - `fab/project/context.md`, `docs/memory/hexokit/architecture/testing.md`, and `docs/memory/hexokit/build-and-release.md`: remove `backend-stock-tmux` references and document every remaining tmux dependency waiting for `gridd` / separate migration with explicit blocker and handoff.
- **Verified live tmux dependencies retained until `gridd` / separate migration (explicit blockers)**:
  1. Daemon launcher & restart (`cmd/grid/serve.go`, `internal/daemon/{daemon,restart,managedpath,envsync,seed_home}.go`, `autostart/systemd.go`) — blocked on `gridd` standalone supervisor.
  2. Sibling services (`grid-jobs`, `grid-code-server`, `grid-gui`, `grid-openai-mcp`, `grid-gh-hooks` under `internal/daemon/` & `cmd/grid/gui_supervise.go`) — blocked on `gridd` sibling-service migration.
  3. Host Operator & triage execution (`grid-daemon/_rk-operator`, `internal/operator*`, `api/terminals_ws.go`, `QuakeTerminal`, `PlanOperatorPane`) — blocked on Host Operator `gmuxd` + `gridd` migration.
  4. One-way `Import from tmux` (`POST /api/grid/import-tmux`, `GET /api/servers`, `internal/snapshot/`, `internal/gridstore/import_tmux.go`) — retained migration bridge for users importing existing tmux workspaces.
  5. Runtime stock-tmux graceful dial fallback in `internal/tmuxctl/client.go` (`_rk-ctl` anchor + `-CC` PTY) and `internal/tmux/cmdpipe.go` (`errNoSessions`) — must stay alive while `grid-daemon`, sibling services, Host Operator, and `Import from tmux` can still run on hosts whose optional system `tmux` is stock; retire together with `internal/tmuxctl` / `configs/tmux/pinned-version.env` / `scripts/ensure-pinned-tmux.sh` / `tmux-guard` once `gridd` + Host Operator cutover lands.

### 6. Documentation & Memory Updates (`docs/memory/hexokit/`)

Update memory files to reflect post-cleanup present truth and document every intentionally retained legacy reference (e.g., `GET /api/servers` + `POST /api/grid/import-tmux` for one-way tmux import, `GET /api/sessions` + `/ws/terminals` + operator/cron/send/upload routes for Host Operator, `/present/*`, `/code/*`, `/proxy/*`, `internal/{tmux,snapshot,layoutspec,riff,wt}` for CLI/MCP/sibling services, `gridd` migration blockers for remaining tmux dependencies, and `docs/memory/hexokit/` provenance naming).

## Affected Memory

- `hexokit/api-and-sockets`: (modify) Remove retired legacy HexoKit HTTP route rows and explicitly document the retained Host Operator, tmux-import, CLI/MCP, and surface compatibility routes
- `hexokit/architecture/testing`: (modify) Update measured test/fixture/demo inventory after removing unused E2E helpers, obsolete legacy demos, and the retired `backend-stock-tmux` CI job + `ci-gate` entry; document `gridd` blockers for remaining pinned-tmux test lanes
- `hexokit/build-and-release`: (modify) Remove retired `backend-stock-tmux` CI lane reference from pinned-tmux section
- `hexokit/ui/routes-and-shell`: (modify) Remove stale prose referencing retired `AppShell`, `SessionTiles`, `RecoverySection`, `Zen`, `Pop out`, and tmux tab/group `NewSheetHost` flows; document active Grid routes and `SHL-161` coordination boundary
- `hexokit/ui/dialogs-and-state`: (modify) Update `NewSheetHost` (workspace-only Grid flow) and remove references to pruned dead hooks/contexts (`use-open-targets`, `zen-context`, etc.)
- `hexokit/ui/top-bar`: (modify) Remove stale `OpenButton`/`useOpenTargets`/`popout` top-bar slot references
- `hexokit/desktop-shell`: (modify) Record desktop shell cleanup findings and any intentionally retained desktop compatibility paths

## Impact

- **Backend Go (`app/backend/api/`)**: `router.go` + ~15–20 legacy handler files & their route-only `*_test.go` files removed/trimmed; `TmuxOps` and `Server` struct trimmed of dead handler-only methods/fields. Zero changes to live services, `internal/*` packages still backing CLI/MCP/Operator/Plan Machine/import-tmux, or `.github/workflows/*` / `scripts/*`.
- **Frontend SPA (`app/frontend/src/`)**: `api/client.ts` (~65 dead exports removed), `new-sheet-host.tsx`, `workspace-launcher-overlay.tsx`, `settings-registry-seam.ts`, `contexts/top-bar-slot-context.tsx`, and removal of dead hooks/contexts/libs (`use-open-targets`, `use-create-group`, `use-create-tab`, `use-sessions-scope`, `zen-context`, `layout-drop`, `gui-geometry`, `last-window-per-server`, etc.) plus their colocated unit tests.
- **Desktop Shell (`app/desktop/`)**: Audit of `src/local-daemon.ts`, `src/popout.ts`, `src/main.ts`, `src/preload.ts`, and cleanup of obsolete legacy `tests/demo/*.demo.ts` specs.
- **Tests & Fixtures (`app/frontend/tests/`, `app/desktop/tests/`, `app/backend/tests/`)**: Removal of 7 unused E2E helpers (`_gui*.ts`, `_codex-hook-replay.ts`, `_pinned-window-fit.*`, `_switch-network.ts`, `_web-tile.ts`), cleanup of obsolete legacy `.demo.ts` specs, cleanup of stale legacy route stubs in surviving E2E specs, and verified full qualification via `just` recipes (`just lint`, `just check`, `just test-backend`, `just test-backend-race`, `just test-frontend`, `just test-demo`, `just test-e2e` shards, desktop tests, `just build`).
- **Measured Baseline Inventory (at `main` `13196bab`)**:
  - Go test files: `585`
  - Frontend unit test files: `286`
  - Frontend E2E specs: `36` (`210+` tests) · E2E helpers (`_*`): `24`
  - Frontend demo specs: `134`
  - Desktop unit test files: `23` · Desktop E2E specs: `8` (`33` tests) · Desktop demo specs: `27`
  - Backend demo specs: `49`

## Open Questions

None — all scope boundaries, coordination constraints with SHL-166 (PR #2), SHL-161, and SHL-154, and preservation invariants are established by the issue brief and codebase audit.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Do not introduce a new shared URL prefix or restructure active Grid routes (`/`, `/workspace*`, `/grid*` redirects, `/plan/$id`, dev harnesses `/__controls` & `/__grid-terminal`, `NotFoundPage`); preserve them as-is | Checked `SHL-161` (Backlog) via `xk plan issue show SHL-161` — `SHL-161` owns evaluating internal UI view consolidation and a shared URL prefix | S:95 R:95 A:100 D:100 |
| 2 | Certain | Retire only the obsolete `backend-stock-tmux` job and its `ci-gate` references in `.github/workflows/ci.yml` (plus `GRID_TEST_STOCK_TMUX` opt-outs in `scripts/test-backend*.sh`, untouched by `SHL-154` PR #6) per user-approved scope update; leave all other workflows, runner scripts (`scripts/test-e2e.sh`, `run-check.mjs`, `playwright-exec.mjs`, `bench-terminal.sh`), shard counts, and `plan-dag.spec.ts` timeout investigation with `SHL-154` | User-approved scope update before merge, reconciled directly against `SHL-154` PR #6 (`261230-qj9h-modernize-ci-workflows-optimize-shards`), which only added `timeout-minutes: 10` to `backend-stock-tmux` and did not modify `ci-gate` or `scripts/test-backend*.sh` | S:100 R:95 A:100 D:100 |
| 3 | Certain | Preserve all active imported-tmux, Host Operator, browser-shim, CLI, MCP, and surface routes (`GET /api/servers`, `POST /api/servers/wake`, `POST /api/grid/import-tmux`, `GET /api/sessions`, `POST /api/sessions/{session}/upload`, `POST /api/windows/{windowId}/{send,operator-request,open-url}`, `POST /api/operator-request`, `/api/operator/*`, `/api/cron*`, `/api/preview-scope`, `/ws/terminals`, `/present/*`, `/code/*`, `/proxy/*`, `/mcp`) and all `internal/*` Go packages used by `cmd/grid/` or `internal/mcp/` | Explicitly required by SHL-163 brief ("Preserve active Grid, imported tmux, operator, browser and mobile behavior") and verified against repo caller matrix | S:95 R:85 A:95 D:95 |
| 4 | Certain | Remove confirmed zero-caller legacy HexoKit HTTP routes & handlers from `app/backend/api/` (legacy tmux session/server/window/layout/web-tab/closed-ring CRUD, `/api/keybindings`, `/api/recovery*`, `/api/tmux/{reload-config,init-conf}`, `/api/open`, `/api/open-apps`, `/api/status/refresh`, `/api/hop/clone-workspace`, `/api/riff` POST, `/api/git/wt-targets`, `/api/windows/{id}/{code-workspace,code-bridge,code-open}`) after double-checking zero callers across frontend, desktop, CLI, MCP, and `code-bridge` | Static caller audit shows zero callers outside dead `api/client.ts` functions and route unit tests; easily reversible via git if any external consumer surfaces | S:85 R:75 A:85 D:80 |
| 5 | Certain | Remove obsolete legacy tmux-route demo specs (`app/frontend/tests/demo/*.demo.ts` and `app/desktop/tests/demo/*.demo.ts` that navigate to retired `/$server/$window` routes) along with the 7 E2E helper files (`_gui*.ts`, `_codex-hook-replay.ts`, `_pinned-window-fit.*`, `_switch-network.ts`, `_web-tile.ts`) that have zero active E2E callers | Retired `/$server/$window` routes render `NotFoundPage` so these demos cannot execute on Grid; deleting them eliminates dead fixtures while preserving all active Grid, Plan, Settings, Operator, and Desktop demos | S:80 R:80 A:85 D:75 |
| 6 | Confident | Keep `app/desktop/src/popout.ts` / `shell:popout` intact (documented as intentionally retained desktop shell capability) unless audit confirms zero coupling with `web-views.ts` / Constitution § PR Evidence, while removing confirmed zero-writer frontend `popout`/`zen` slot dead code | Desktop `popout.ts` is tightly integrated into `web-views.ts` guest adoption and Constitution § PR Evidence still references shell popout; retaining it avoids destabilizing `app/desktop/src/main.ts` while frontend zero-writer state is cleanly removed | S:70 R:80 A:75 D:65 |
| 7 | Confident | Leave `scripts/bench-terminal.sh` untouched (SHL-154 runner-script boundary) and document `app/frontend/tests/bench/terminal-bench.spec.ts` as an intentionally noted legacy tmux benchmark pending Grid benchmark follow-up | `scripts/bench-terminal.sh` invokes `terminal-bench.spec.ts`; modifying runner scripts conflicts with SHL-154's boundary | S:75 R:85 A:80 D:75 |

7 assumptions (5 certain, 2 confident, 0 tentative, 0 unresolved).
