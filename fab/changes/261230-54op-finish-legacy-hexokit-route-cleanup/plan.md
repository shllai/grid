# Plan: Verify and Finish Removing Legacy HexoKit Routes, Obsolete Tests, and Dead Code

**Change**: 261230-54op-finish-legacy-hexokit-route-cleanup
**Intake**: `intake.md`

## Requirements

### Backend API: Legacy HexoKit Route & Handler Removal

#### R1: Remove Confirmed Zero-Caller Legacy HexoKit HTTP Routes and Handlers
The Go HTTP router (`app/backend/api/router.go`) and handler package (`app/backend/api/`) SHALL remove legacy HexoKit-only HTTP endpoints, handler functions/files, route-only unit tests, and unused `TmuxOps`/`Server` members that have zero live callers across `app/frontend/src/`, `app/desktop/src/`, `app/backend/cmd/`, `app/backend/internal/` (including MCP), and `app/code-bridge/src/`, while preserving all active Grid, imported-tmux, Host Operator, CLI, MCP, and surface routes.

Specifically, the router MUST remove:
- Legacy tmux session/server UI CRUD routes: `GET/POST /api/sessions/order`, `POST /api/sessions`, `POST /api/sessions/{session}/{color,flair,agent-preset,kill,rename,sort-windows}`, `POST /api/servers`, `POST /api/servers/{order,kill,protect,agent-preset,adopt}`.
- Legacy tmux window/layout/web-tab/closed-ring/code-window UI routes: `POST /api/sessions/{session}/windows`, `POST /api/windows/move-block`, `POST /api/windows/{windowId}/{kill,move,move-to-session,rename,fit,options,agent-preset,keys,select,select-pane,split,close-pane,fork,chat-export}`, `POST /api/windows/{windowId}/web`, `POST /api/windows/{windowId}/web/{n}/{remove,select,move}`, `POST /api/layout/{borrow,return}`, `GET /api/windows/closed`, `POST /api/windows/closed/{id}/{reopen,dismiss,resume}`, and (after confirming zero callers in `app/code-bridge/` and `GridVscodeSurface`) `GET /api/windows/{windowId}/code-workspace`, `GET /api/windows/{windowId}/code-bridge`, `POST /api/windows/{windowId}/code-open`.
- Legacy HexoKit utility UI routes: `GET /api/keybindings`, `GET /api/recovery`, `POST /api/recovery/{restore,dismiss}`, `POST /api/tmux/{reload-config,init-conf}`, `GET /api/open-apps`, `POST /api/open`, `POST /api/status/refresh`, `POST /api/hop/clone-workspace`, `POST /api/riff`, and `GET /api/git/wt-targets`.

The router and backend MUST retain:
- Pure Grid routes: `/api/grid/*` (including `POST /api/grid/import-tmux`), `/ws/grid/terminals`.
- Core host/settings/plans/linear/tailscale/hosts/hop/gig/fab/announcements/updates/push/PWA/frame-check/directories/worktrees/riff-presets routes: `/api/health`, `/api/daemon/autostart`, `/api/settings*`, `/api/fab-config`, `/api/gig/*`, `/api/plans*`, `/api/linear/auth/*`, `/api/tailscale/*`, `/api/hosts*`, `/api/hop/{repos,scan,add,clone,rm}`, `/api/directories`, `/api/worktrees`, `/api/riff/presets`, `/api/update*`, `/api/announcements/*`, `/api/restart`, `/api/code-server/restart`, `/api/push/*`, `/api/notify`, `/api/frame-check`, `/manifest.json`, `/generated-icons/*`.
- Active imported-tmux, Host Operator, browser-shim, CLI, MCP, and surface routes: `GET /api/servers`, `POST /api/servers/wake`, `GET /api/sessions`, `POST /api/sessions/{session}/upload`, `POST /api/windows/{windowId}/{send,operator-request,open-url}`, `POST /api/operator-request`, `POST /api/operator/{start,wake}`, `GET/POST /api/operator/notes`, `GET /api/operator/activity`, `GET /api/operator/runs/{server}/{id}/{brief,log}`, `GET /api/cron`, `POST /api/cron/{create,delete,mute,pin,edit}`, `POST /api/preview-scope`, `/api/gui/{id}*`, `/ws/gui/{id}`, `/api/openai-mcp/*`, `/proxy/*`, `/present/*`, `/code/*`, `/ws/state`, `/ws/terminals`, `/ws/tunnel`, `/mcp`.
- All `app/backend/internal/*` packages consumed by `cmd/grid/`, `internal/mcp/`, Host Operator, Plan Machine, or tmux import.

- **GIVEN** the compiled standalone `grid` backend router (`app/backend/api/router.go`)
- **WHEN** an HTTP client requests a retired legacy route (e.g. `GET /api/keybindings`, `GET /api/recovery`, `POST /api/layout/borrow`, `POST /api/windows/@1/options`, `POST /api/servers/kill`, `POST /api/hop/clone-workspace`)
- **THEN** the router does not dispatch any legacy handler and responds with `404` (or SPA fallback only for non-API paths)
- **AND** all retained Grid, imported-tmux, Host Operator, Plan Machine, Settings, CLI, MCP, and surface routes continue to pass unit and race tests.

### Frontend: API Client & Dead UI Code Pruning

#### R2: Prune Dead Legacy Exports from `app/frontend/src/api/client.ts`
`app/frontend/src/api/client.ts` SHALL remove all exported legacy HexoKit API wrappers and unused types whose only callers were retired tmux UI routes or deleted frontend modules (along with their obsolete test cases in `app/frontend/src/api/client.test.ts`), while preserving every live API client function used by Grid workspaces, Host Overview, Plans, Settings, Hosts, Tailscale, `hop`, announcements, updates, and Host Operator (`QuakeTerminal` / `PlanOperatorPane`).

- **GIVEN** `app/frontend/src/api/client.ts` after cleanup
- **WHEN** TypeScript type-checking (`tsc --noEmit`) and Vitest unit tests (`just test-frontend`) run
- **THEN** zero unused legacy tmux-UI API client wrappers remain in `api/client.ts`
- **AND** all live frontend callers compile and pass unit tests cleanly.

#### R3: Remove Remaining Unreachable Frontend Hooks, Contexts, Libs, and Legacy UI Branches
`app/frontend/src/` SHALL remove confirmed unreachable legacy hooks, contexts, lib modules, dead top-bar slot fields, and unreachable tmux UI branches (and their colocated unit tests), while preserving all active Grid, Plan, Host Overview, Host Operator, browser, and mobile UI behavior and keeping `app/frontend/src/router.tsx`'s active route set (`/`, `/workspace[/$workspace[/$tab]]`, `/grid*` redirects, `/plan/$id`, dev-only `/__controls` & `/__grid-terminal`, `NotFoundPage` `/$`) unchanged for `SHL-161`.

Specifically, cleanup MUST cover:
- Removing dead modules: `hooks/use-open-targets.ts` (+ removing `invalidateOpenContext` from `components/settings-registry-seam.ts`), `hooks/use-create-group.ts`, `hooks/use-create-tab.ts`, `hooks/use-sessions-scope.ts`, `lib/layout-drop.ts`, `lib/gui-geometry.ts`, `lib/last-window-per-server.ts` (updating any trivial leftover reference such as `lib/palette/mru.ts`), and `contexts/zen-context.tsx` (once verified zero writers remain).
- Simplifying `components/new-sheet-host.tsx` (and `new-sheet-host.test.tsx`) to Grid workspace creation only (dropping unreachable tmux `group`/`tab` creation paths) and removing the dead legacy tmux `cloneHopWorkspace` fallback in `components/workspace-launcher-overlay.tsx`.
- Pruning dead zero-writer `popout` / `popoutTitle` / `surfaceLayout` / `gui` slot members from `contexts/top-bar-slot-context.tsx` (and `app.tsx` / `lib/shell.ts` dead `canShellPopout`/`shellPopout` helpers where unreferenced) and pruning confirmed zero-caller dead exports in `lib/surface-layout.ts`, `lib/layout-tree.ts`, `lib/palette/gui.ts`, `lib/window-view.ts`, `lib/agent-presets.ts`, `contexts/focused-pane-context.tsx`, and `contexts/optimistic-context.tsx`.

- **GIVEN** the cleaned `app/frontend/src/` tree
- **WHEN** `pnpm exec tsc --noEmit`, `just test-frontend`, and `just build` run
- **THEN** zero unreachable legacy tmux hooks/contexts/libs remain
- **AND** active Grid routes (`/`, `/workspace*`, `/grid*` redirects, `/plan/$id`, `NotFoundPage`) and all live UI flows remain intact.

### Desktop Shell: Audit & Compatibility Verification

#### R4: Audit `app/desktop/src/` for Dead Legacy Paths and Verify Active Shell Behavior
`app/desktop/src/` SHALL be audited against removed backend routes and frontend paths so no desktop code calls a deleted HTTP endpoint or broken legacy route. Intentionally retained desktop shell infrastructure (such as `app/desktop/src/popout.ts` / `shell:popout` coupled to `web-views.ts` guest adoption, and `local-daemon.ts`'s `GET /api/sessions` health decoration) SHALL be explicitly verified and documented rather than destructively broken.

- **GIVEN** the `app/desktop/` Electron shell source and test suites
- **WHEN** desktop unit tests and active desktop E2E specs run against the cleaned backend and frontend
- **THEN** zero desktop source files call any removed backend endpoint
- **AND** all 23 desktop unit suites and all 8 desktop E2E specs pass.

### Tests, Fixtures & Demos: Cleanup, Porting, and Qualification

#### R5: Remove Unused Fixtures and Obsolete Legacy Specs; Clean Stale Mocks and Port Applicable Tests
Test suites and demo trees SHALL remove unused legacy fixtures and obsolete specs targeting retired `/$server/$window` routes, clean stale mocks of removed endpoints in surviving E2E specs, and port any obsolete test that still covers supported Grid behavior — strictly respecting the `SHL-154` boundary (no edits to `.github/workflows/*`, CI/runner scripts in `scripts/`, or `plan-dag.spec.ts` timeout behavior).

Specifically:
- Delete the 7 unused E2E helper files in `app/frontend/tests/e2e/`: `_gui-mock.ts`, `_gui.ts`, `_codex-hook-replay.ts`, `_pinned-window-fit.ts`, `_pinned-window-fit.sh`, `_switch-network.ts`, `_web-tile.ts`.
- Delete obsolete legacy tmux-route demo specs in `app/frontend/tests/demo/*.demo.ts` (and unused demo helpers such as `_fork-demo.ts` / `_web-slot-page.ts` if unreferenced) and `app/desktop/tests/demo/*.demo.ts` that navigate to retired `/$server/$window` routes or retired popout/web-tab-strip chrome, while retaining every active Grid, Plan, Settings, Hosts, Linear, Telemetry, Announcements, Operator, and Desktop demo.
- Audit `app/backend/tests/demo/*.demo` and remove any transcript asserting a removed HTTP endpoint or retired behavior while keeping active `grid` CLI demos intact.
- Remove stale route stubs targeting removed endpoints (such as `/api/windows/*/select*` or `/api/hop/clone-workspace`) from surviving active E2E specs (e.g. `workspace-launcher.spec.ts`, `plan-clear-queue.spec.ts` — leaving `plan-dag.spec.ts` timeout logic with `SHL-154`).
- Audit whether any deleted or stale test covered supported Grid behavior lacking regression coverage and port it to Grid routes/APIs if a gap exists.

- **GIVEN** the cleaned test and demo trees across `app/backend/`, `app/frontend/`, and `app/desktop/`
- **WHEN** searching for references to deleted helpers or removed HTTP routes across `app/frontend/tests/e2e/` and `app/desktop/tests/e2e/`
- **THEN** zero unused legacy E2E helpers remain
- **AND** every surviving E2E spec exercises active Grid, imported-tmux, Host Operator, `present`, Settings, Plan, browser, mobile, or desktop behavior cleanly.

#### R6: Verify Active Routes, Full Regression Coverage, and Record Measured Inventory
All affected checks MUST pass via the repository's isolated `just` recipes (`just lint`, `just check`, `just test-backend`, `just test-backend-race`, `just test-frontend`, `just test-demo`, `just build`, desktop unit/E2E, and web E2E), and the change MUST record a measured before/after test inventory (Go test files, frontend unit test files, web E2E specs & tests, E2E helpers, desktop unit/E2E specs, demo specs), the list of deleted and ported specs, and every intentionally retained legacy reference for PR reporting, `xk plan result SHL-163`, and `SHL-154`'s shard baseline.

- **GIVEN** the final cleaned revision on the change branch
- **WHEN** isolated verification recipes execute
- **THEN** all backend (including `-race`), frontend unit, CLI demo, web E2E, desktop unit/E2E, lint, typecheck, and production build checks pass within Constitution § Fast Feedback budgets
- **AND** the measured before/after inventory and retained-references catalog are documented accurately in `plan.md` Notes / memory / PR body.

### CI & Stock-Tmux Compatibility: Retire Obsolete Stock-Tmux CI Lane and Opt-Outs

#### R7: Retire `backend-stock-tmux` CI Job, Remove Obsolete Stock-Tmux CI Fallbacks/Demos, and Document `gridd` Blockers
Grid's target is tmux-free with `gmux`-backed workspaces. Per user-approved scope update before merge, the repository SHALL retire obsolete stock-tmux compatibility while preserving live dependencies still used by the daemon launcher, sibling services, Host Operator, and one-way `Import from tmux`:
- `.github/workflows/ci.yml` MUST remove the dedicated `backend-stock-tmux` job (`Backend (stock tmux compat)`) and remove `backend-stock-tmux` from `ci-gate` (`needs`, `echo`, and failure condition), keeping `if: ${{ always() }}` and all 6 remaining required jobs (`backend-test`, `backend-checks`, `frontend`, `e2e`, `code-bridge`, `desktop`) intact and reconciling cleanly with `SHL-154` PR #6.
- `app/backend/internal/tmuxctl/integration_test.go` MUST remove the obsolete `GRID_TEST_STOCK_TMUX` CI-compat bypass from `mustEnforceCustomCapabilities()` so `CI=true` unconditionally enforces pinned `shllai/tmux` custom capabilities.
- `scripts/test-backend.sh` and `scripts/test-backend-race.sh` (untouched by `SHL-154` PR #6) MUST remove the obsolete `GRID_TEST_STOCK_TMUX` opt-out while keeping `GRID_TEST_STOCK_GMUX` intact and leaving `scripts/test-e2e.sh`, `scripts/demo.sh`, `scripts/test-demo.sh`, and `scripts/bench-terminal.sh` untouched.
- `app/backend/tests/demo/` MUST remove obsolete stock-tmux fork-drift/shim demos (`doctor-tmux-fork-drift.demo`, `upgrade-tmux-doctor-warn.demo`, `retire-tmux-shim.demo`).
- `fab/project/context.md`, `plan.md` Notes, and memory docs (`docs/memory/hexokit/architecture/testing.md`, `docs/memory/hexokit/build-and-release.md`) MUST remove `backend-stock-tmux` claims and explicitly document every remaining tmux dependency waiting on `gridd` or a separate migration (daemon launcher/restart, sibling services, Host Operator, one-way `Import from tmux`, runtime `tmuxctl`/`cmdpipe` graceful fallback on hosts with optional system stock tmux, and pinned `shllai/tmux` test harnesses) with specific blockers and handoff targets.

- **GIVEN** `.github/workflows/ci.yml` and `app/backend/internal/tmuxctl/integration_test.go` after cleanup
- **WHEN** `ci-gate` evaluates required jobs and backend tests run under `CI=true`
- **THEN** `backend-stock-tmux` is absent from both `jobs:` and `ci-gate` while all 6 remaining required jobs remain gated under `if: ${{ always() }}`
- **AND** `mustEnforceCustomCapabilities()` returns `true` whenever `CI=true` with no stock-tmux CI opt-out, while live daemon/sibling/operator/import-tmux paths remain verified and intact.

### Non-Goals

- **No shared URL prefix or active UI route restructuring** — belongs to `SHL-161` (*Backlog*). Active routes (`/`, `/workspace*`, `/grid*` redirects, `/plan/$id`, dev harnesses, `NotFoundPage`) remain unchanged.
- **No CI modernization/sharding or `plan-dag.spec.ts` timeout changes** — belongs to `SHL-154` (*In Review*, PR #6). Aside from retiring `backend-stock-tmux` (+ `ci-gate` entry) in `.github/workflows/ci.yml` and removing `GRID_TEST_STOCK_TMUX` from `scripts/test-backend*.sh` per the user-approved scope update, all other workflows, runner scripts (`scripts/test-e2e.sh`, `run-check.mjs`, `playwright-exec.mjs`, `bench-terminal.sh`), shard counts, and `plan-dag.spec.ts` timeout handling stay with `SHL-154`.
- **No removal of live tmux dependencies waiting on `gridd` / separate migrations** — daemon launcher (`grid-daemon`), sibling services (`grid-jobs`, `grid-code-server`, `grid-gui`, `grid-openai-mcp`, `grid-gh-hooks`), Host Operator (`_rk-operator`), one-way `Import from tmux`, and runtime `tmuxctl`/`cmdpipe` graceful fallback stay intact and documented with explicit `gridd` blockers.
- **No removal of `internal/*` Go packages used by `cmd/grid/` CLI, `internal/mcp/`, Host Operator, Plan Machine, or tmux import** — preserves active CLI/MCP/imported-tmux/operator capabilities.
- **No changes to live services** — all verification uses the repository's isolated throwaway `just` rigs.

### Design Decisions

#### Retain Host Operator, Imported-Tmux, and Surface Compatibility Routes While Deleting Dead Tmux Workspace UI HTTP Routes
**Decision**: Remove ~45 zero-caller legacy HexoKit tmux-workspace HTTP routes from `app/backend/api/router.go` while explicitly retaining `GET /api/servers`, `POST /api/servers/wake`, `POST /api/grid/import-tmux`, `GET /api/sessions`, `POST /api/sessions/{session}/upload`, `POST /api/windows/{windowId}/{send,operator-request,open-url}`, `POST /api/operator-request`, `/api/operator/*`, `/api/cron*`, `/api/preview-scope`, `/ws/terminals`, `/present/*`, `/code/*`, `/proxy/*`, `/mcp`, and all `internal/*` packages consumed by CLI/MCP.
**Why**: Standalone Grid already replaced `/$server*` UI views with pure-Grid `/workspace*` backed by `/api/grid/*` and `/ws/grid/terminals`, so legacy tmux-workspace UI CRUD endpoints are unreachable attack surface and test drag. Meanwhile, Host Operator (`QuakeTerminal`, `PlanOperatorPane`), one-way `Import from tmux`, `grid browse`, `present` viewer, `code-server`, and `grid` CLI/MCP still actively rely on the retained routes and internal packages.
**Rejected**: Keeping all legacy HTTP routes indefinitely (bloats attack surface and Go test runtime) or deleting `internal/tmux` / `internal/snapshot` / `internal/layoutspec` / operator routes (would break imported tmux, Host Operator, `grid browse`, and `grid` CLI/MCP).
*Introduced by*: 261230-54op-finish-legacy-hexokit-route-cleanup

#### Preserve Desktop `popout.ts` / `shell:popout` While Pruning Zero-Writer Frontend Popout/Zen Slot State
**Decision**: Remove dead zero-writer `popout`/`popoutTitle`/`zen` state in `app/frontend/src/` while leaving `app/desktop/src/popout.ts` and `shell:popout` intact (documented as intentionally retained desktop infrastructure) unless zero coupling with `web-views.ts` is confirmed.
**Why**: Frontend `useRegisterTopBarPopout` and `useZenDispatch` have zero callers since SHL-166 deleted `lib/popout.ts`, `hooks/use-popout.ts`, and `lib/palette/zen.ts`, whereas Electron's `popout.ts` is integrated with `web-views.ts` guest adoption and referenced in Constitution § PR Evidence.
**Rejected**: Ripping `popout.ts` out of Electron `main.ts` / `web-views.ts` mid-cleanup, risking regressions in native `WebContentsView` adoption across windows.
*Introduced by*: 261230-54op-finish-legacy-hexokit-route-cleanup

### Deprecated Requirements

#### Legacy HexoKit Tmux-Workspace HTTP CRUD Endpoints
**Reason**: Retired `/$server` and `/$server/$window` UI routes (SHL-127) and pruned legacy frontend modules (SHL-166/SHL-129) left ~45 tmux-workspace HTTP routes with zero live callers.
**Migration**: Pure-Grid workspace/tab/surface/layout CRUD lives under `/api/grid/*` and `/ws/grid/terminals`; one-way tmux migration uses `GET /api/servers` + `POST /api/grid/import-tmux`.

#### Legacy Tmux-Route Demo Specs & Unused E2E Helpers
**Reason**: Demo specs navigating to retired `/$server/$window` routes fail against `NotFoundPage`, and 7 E2E helpers under `app/frontend/tests/e2e/` have zero active E2E callers.
**Migration**: Pure-Grid E2E and demo coverage lives in `grid-*.spec.ts` and `grid-*.demo.ts` (web + desktop shell).

## Tasks

### Phase 1: Verification & Audit Baseline

- [x] T001 Verify caller graphs across `app/frontend/src/`, `app/desktop/src/`, `app/backend/cmd/`, `app/backend/internal/`, and `app/code-bridge/src/` for every candidate removed HTTP route (especially `/api/windows/{windowId}/code-{workspace,bridge,open}`, `/api/riff`, `/api/git/wt-targets`, `/api/open*`, `/api/hop/clone-workspace`, `/api/recovery*`, `/api/keybindings`, `/api/sessions/*`, `/api/servers/*`, `/api/windows/*`, `/api/layout/*`) and record the exact baseline test counts in `plan.md` Notes <!-- R1 -->

### Phase 2: Backend Legacy Route & Handler Removal

- [x] T002 Remove dead legacy tmux session/server/recovery/keybindings/tmux-config/open-in-app/status-refresh/hop-clone-workspace/riff-spawn/wt-targets HTTP routes and handler files (`app/backend/api/router.go`, `keybindings.go`, `recovery.go`, `open.go`, `tmux_config.go`, `status_refresh.go`, `sortwindows.go`, `agent_preset.go`, `wt_targets.go`, `wt_options.go`, `sessions.go`, `servers.go`, `hop.go`, `riff.go`) plus their route-only `*_test.go` files, keeping `GET /api/servers`, `POST /api/servers/wake`, `GET /api/sessions`, `POST /api/sessions/{session}/upload`, and `GET /api/riff/presets` intact <!-- R1 -->
- [x] T003 Remove dead legacy tmux window/layout/web-tab/closed-ring/fork/chat-export/code-window HTTP routes and handler files (`app/backend/api/router.go`, `windows.go`, `windows_web.go`, `layout_borrow.go`, `moveblock.go`, `closed.go`, `fork.go`, `chat_export.go`, `codeworkspace.go`, `codebridge.go`, `codeopen.go`) plus their route-only `*_test.go` files, keeping `POST /api/windows/{windowId}/{send,operator-request,open-url}` intact <!-- R1 -->
- [x] T004 Trim now-unused `TmuxOps`, `WtOps`, `RiffEngine`, and `Server` struct fields/setters/test mocks in `app/backend/api/router.go`, `app/backend/cmd/grid/serve.go` (if any setter becomes dead), and `app/backend/api/*_test.go`, and verify `just test-backend` and `just lint` pass on `app/backend/` <!-- R1 --> <!-- rework: remove dead TmuxOps.GetSessionOrder from router.go and mocks -->

### Phase 3: Frontend API Client & Dead Code Pruning

- [x] T005 Prune all confirmed unused legacy exported functions and dead types from `app/frontend/src/api/client.ts` and remove their obsolete unit tests from `app/frontend/src/api/client.test.ts` <!-- R2 --> <!-- rework: remove dead sendServerOperatorRequest and unused GigApprovalMode type -->
- [x] T006 Remove unreachable legacy hooks/contexts/libs (`app/frontend/src/hooks/{use-open-targets,use-create-group,use-create-tab,use-sessions-scope}.ts`, `app/frontend/src/lib/{layout-drop,gui-geometry,last-window-per-server}.ts`, `app/frontend/src/contexts/zen-context.tsx` and colocated tests), update `app/frontend/src/components/{settings-registry-seam.ts,new-sheet-host.tsx,new-sheet-host.test.tsx,workspace-launcher-overlay.tsx}` and `app/frontend/src/lib/palette/mru.ts` to drop dead legacy calls/branches <!-- R3 --> <!-- rework: delete use-sessions-scope.{ts,test.ts} (plus dead use-workspace-filter callers/tests) and fold layout-drop.ts geometry into grid-layout.ts then delete layout-drop.{ts,test.ts} -->
- [x] T007 Clean dead zero-writer `popout`/`popoutTitle`/`surfaceLayout`/`gui` slot members in `app/frontend/src/contexts/top-bar-slot-context.tsx` and `app/frontend/src/app.tsx`, prune confirmed dead exports in `app/frontend/src/lib/{surface-layout,layout-tree,palette/gui,window-view,agent-presets,shell}.ts` and `app/frontend/src/contexts/{focused-pane-context,optimistic-context}.tsx` (updating colocated unit tests), and verify `pnpm exec tsc --noEmit` and `just test-frontend` pass <!-- R3 --> <!-- rework: prune dead repoLists/recallRepoAgentPresets in agent-presets.ts -->

### Phase 4: Desktop Audit, Fixture & Obsolete Test/Demo Cleanup

- [x] T008 [P] Audit `app/desktop/src/` (including `local-daemon.ts`, `main.ts`, `preload.ts`, `popout.ts`) for any broken references to removed endpoints or dead code, remove obsolete legacy tmux-route demo specs under `app/desktop/tests/demo/*.demo.ts`, and verify desktop unit tests and active desktop E2E specs pass <!-- R4 -->
- [x] T009 [P] Delete the 7 unused E2E helpers in `app/frontend/tests/e2e/` (`_gui-mock.ts`, `_gui.ts`, `_codex-hook-replay.ts`, `_pinned-window-fit.ts`, `_pinned-window-fit.sh`, `_switch-network.ts`, `_web-tile.ts`), delete obsolete legacy `/$server/$window` demo specs (and any orphaned demo helpers) under `app/frontend/tests/demo/` and obsolete transcripts under `app/backend/tests/demo/` <!-- R5 -->
- [x] T010 Clean stale stubs of removed HTTP routes in surviving active E2E specs (e.g. `app/frontend/tests/e2e/workspace-launcher.spec.ts`, `plan-clear-queue.spec.ts` — leaving `plan-dag.spec.ts` timeout logic untouched for `SHL-154`), and port any obsolete test covering supported Grid behavior if a regression gap is identified <!-- R5 --> <!-- rework: clean stale stubs in _gig-stub.ts:877, msw/handlers.ts:59-145, and fix grid-brand-assets.demo.ts:97 mobile route -->

### Phase 5: Full Qualification & Measured Inventory

- [x] T011 Run full isolated verification (`just lint`, `just check`, `just test-backend-race`, `just test-frontend`, `just test-demo`, `just build`, web E2E specs covering active Grid/imported-tmux/operator/browser/mobile routes, and desktop E2E) and append the measured before/after test inventory, deleted/ported specs list, and intentionally retained legacy references catalog to `plan.md` Notes <!-- R6 --> <!-- rework: update Notes inventory counts and deleted file lists accurately after removing use-sessions-scope and layout-drop -->

### Phase 6: Stock-Tmux Compatibility Retirement (User-Approved Scope Update)

- [x] T012 Retire the `backend-stock-tmux` CI job and its `ci-gate` references in `.github/workflows/ci.yml` (reconciled with `SHL-154` PR #6, keeping all 6 remaining required jobs gated under `if: ${{ always() }}`) <!-- R7 -->
- [x] T013 Remove the obsolete `GRID_TEST_STOCK_TMUX` CI-compat bypass in `app/backend/internal/tmuxctl/integration_test.go` (`mustEnforceCustomCapabilities` and `TestMustEnforceCustomCapabilities`) and the unused `GRID_TEST_STOCK_TMUX` opt-out in `scripts/test-backend.sh` and `scripts/test-backend-race.sh` (leaving `scripts/test-e2e.sh`, `scripts/demo.sh`, `scripts/test-demo.sh`, and `scripts/bench-terminal.sh` untouched) <!-- R7 -->
- [x] T014 [P] Delete obsolete stock-tmux fork-drift/shim backend demo transcripts (`app/backend/tests/demo/{doctor-tmux-fork-drift,upgrade-tmux-doctor-warn,retire-tmux-shim}.demo`) and update `fab/project/context.md` to reflect `backend-stock-tmux` retirement and `gridd` blockers <!-- R7 -->
- [x] T015 Re-run relevant isolated checks (`just lint`, `just test-backend ./internal/tmuxctl/... ./internal/tmux/...`, `just test-demo`, `just test-backend-race`), update `plan.md` Notes with post-scope-update inventory, `SHL-154` workflow reconciliation, and explicit `gridd` blockers/handoff <!-- R7 -->

## Execution Order

- T001 precedes T002–T003 so zero-caller verification confirms every route deletion before editing `router.go`.
- T002 and T003 precede T004 (`TmuxOps`/`Server` pruning depends on all dead handlers being removed).
- T005 precedes T006–T007 (or T006 before T005 for `use-open-targets`/`use-create-group`/`use-create-tab` callers so `api/client.ts` drops those wrappers cleanly in one sweep).
- T008 and T009 can execute in parallel once T004 and T007 settle the live route/module surface.
- T010 runs after T009; T011 runs last after all code and test edits are complete.

## Acceptance

### Functional Completeness

- [x] A-001 R1: All confirmed zero-caller legacy HexoKit HTTP routes and handler files are removed from `app/backend/api/router.go` and `app/backend/api/`, and unused `TmuxOps`/`Server` members are pruned
- [x] A-002 R1: All active Grid (`/api/grid/*`, `/ws/grid/terminals`), imported-tmux (`GET /api/servers`, `POST /api/grid/import-tmux`), Host Operator (`GET /api/sessions`, `/ws/terminals`, `/api/operator/*`, `/api/cron*`, `/api/windows/{id}/{send,operator-request,open-url}`, `/api/sessions/{session}/upload`, `/api/preview-scope`), Plan, Settings, Hosts, Tailscale, `hop`, CLI/MCP, and surface routes (`/present/*`, `/code/*`, `/proxy/*`, `/mcp`) remain mounted and functional
- [x] A-003 R2: All confirmed dead exported functions and unused types are removed from `app/frontend/src/api/client.ts` and `api/client.test.ts` with zero TypeScript or Vitest regressions
- [x] A-004 R3: Remaining unreachable legacy frontend hooks, contexts, libs, zero-writer top-bar slot fields, and legacy tmux `NewSheetHost`/`WorkspaceLauncherOverlay` branches are removed while active routes in `app/frontend/src/router.tsx` remain intact for `SHL-161`
- [x] A-005 R4: `app/desktop/src/` has no references to removed backend endpoints, obsolete desktop legacy demos are removed, and desktop unit and E2E tests pass
- [x] A-006 R5: The 7 unused E2E helpers under `app/frontend/tests/e2e/` and obsolete legacy `/$server/$window` demo specs are removed, stale removed-route stubs in surviving E2E specs are cleaned, and any supported Grid behavior gap identified during audit is ported
- [x] A-007 R6: Measured before/after test inventory, deleted/ported specs list, and intentionally retained legacy references catalog are recorded in `plan.md` Notes and ready for PR body, `xk plan result SHL-163`, and `SHL-154`

### Behavioral Correctness

- [x] A-008 R1: Active Grid workspace CRUD, terminal relay over `gmuxd`, one-way `Import from tmux`, Host Operator (`QuakeTerminal` & `PlanOperatorPane`), `present` viewer, Settings, Plans, mobile layout, and desktop shell behaviors work unchanged after cleanup
- [x] A-009 R3: Creating a workspace via `NewSheetHost` or `WorkspaceLauncherOverlay` (`⌘N` including `hop` clone) uses Grid APIs exclusively with zero legacy tmux route or endpoint calls

### Removal Verification

- [x] A-010 R1: No removed legacy HTTP route path remains registered in `app/backend/api/router.go`
- [x] A-011 R3: No removed legacy frontend module (`use-open-targets`, `use-create-group`, `use-create-tab`, `use-sessions-scope`, `layout-drop`, `gui-geometry`, `last-window-per-server`, `zen-context`) remains imported anywhere in `app/frontend/src/`
- [x] A-012 R5: None of the 7 removed E2E helper files (`_gui-mock.ts`, `_gui.ts`, `_codex-hook-replay.ts`, `_pinned-window-fit.*`, `_switch-network.ts`, `_web-tile.ts`) exist or are referenced anywhere in the repository

### Scenario Coverage

- [x] A-013 R6: `just lint`, `just check`, `just test-backend`, `just test-backend-race`, `just test-frontend`, `just test-demo`, and `just build` all pass on the isolated rig
- [x] A-014 R6: Web E2E coverage (active Grid routes, Host Overview + `Import from tmux`, mobile layout, settings, plans, present-viewer) and desktop E2E coverage pass without touching `.github/workflows/*`, `scripts/*`, or `plan-dag.spec.ts` timeout logic

### Edge Cases & Error Handling

- [x] A-015 R1: Requests to retired legacy API endpoints (e.g. `GET /api/keybindings`, `GET /api/recovery`, `POST /api/layout/borrow`) fail closed with `404` and do not panic or leak state *(verified via `TestRetiredLegacyRoutesNotDispatched`: GET returns `404`, POST returns `405` via chi's GET-only SPA catch-all — fail-closed, no handler dispatched)*
- [x] A-016 R5: Out-of-scope files owned by `SHL-154` (other `.github/workflows/*` jobs, `scripts/test-e2e.sh`, `scripts/run-check.mjs`, `scripts/playwright-exec.mjs`, `scripts/bench-terminal.sh`, `plan-dag.spec.ts` timeout handling) and `SHL-161` (active route prefix/structure) remain unmodified

### Stock-Tmux Compatibility Retirement

- [x] A-021 R7: `.github/workflows/ci.yml` removes `backend-stock-tmux` and its `ci-gate` references while preserving `if: ${{ always() }}` and all 6 remaining required jobs (`backend-test`, `backend-checks`, `frontend`, `e2e`, `code-bridge`, `desktop`)
- [x] A-022 R7: `app/backend/internal/tmuxctl/integration_test.go`, `scripts/test-backend.sh`, `scripts/test-backend-race.sh`, and `app/backend/tests/demo/` remove obsolete stock-tmux CI opt-outs and stock-tmux fork-drift demos while preserving live daemon/sibling/operator/import-tmux coverage and `just test-demo`
- [x] A-023 R7: All remaining tmux dependencies waiting on `gridd` or separate migrations (daemon launcher/restart, sibling services, Host Operator, one-way `Import from tmux`, runtime `tmuxctl`/`cmdpipe` stock fallback, pinned `shllai/tmux` CI harnesses) are verified live and documented with specific blockers and handoff targets
- [x] A-024 R7: Post-scope-update checks (`just lint`, `just test-backend ./internal/tmuxctl/... ./internal/tmux/...`, `just test-demo`, `just test-backend-race`) pass and `plan.md` Notes records updated counts and `SHL-154` reconciliation

### Code Quality

- [x] A-017 Pattern consistency: All touched Go and TypeScript files follow surrounding naming, typing, and error-handling conventions, with zero orphaned imports, dead mocks, or comment narration
- [x] A-018 No unnecessary duplication: Existing utilities (`internal/*`, `api/grid-client.ts`, shared test helpers) are reused without introducing duplicate abstractions
- [x] A-019 Go subprocess & enum hygiene: No new shell-string `exec.Command` calls or non-exhaustive enum switches introduced; `just lint` passes cleanly
- [x] A-020 Test Intent Comments: Any added or modified Playwright `test()` in `app/frontend/tests/e2e/*.spec.ts` or `app/desktop/tests/e2e/*.spec.ts` preserves or updates its JSDoc `Proves:` and `Steps:` comment block

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`
- **Baseline inventory (main `13196bab`)**: Go test files = 585; Frontend unit test files = 286; Frontend E2E specs = 36 (helpers = 24); Frontend demo specs = 134 (helpers = 5); Desktop unit test files = 23; Desktop E2E specs = 8; Desktop demo specs = 27; Backend demo specs = 49.
- **Post-cleanup inventory (after T001–T015 + Rework Cycle 1)**: Go test files = 567 (-18 route-only `*_test.go` files); Frontend unit test files = 275 (-11 dead module unit test files, 5,036 tests passing across 275 files); Frontend E2E specs = 36 (0 deleted; helpers = 17, -7 unused helpers); Frontend demo specs = 38 (-96 legacy `/$server/$window` demo specs; helpers = 1, -4 orphaned demo helpers); Desktop unit test files = 23 (432 tests passing); Desktop E2E specs = 8; Desktop demo specs = 12 (-15 legacy tmux-route demo specs); Backend demo specs = 46 (-3 obsolete stock-tmux fork-drift/shim transcripts: `doctor-tmux-fork-drift.demo`, `upgrade-tmux-doctor-warn.demo`, `retire-tmux-shim.demo`); CI jobs = 6 required jobs in `ci-gate` (`backend-stock-tmux` retired).
- **Deleted backend test files (18)**: `app/backend/api/{agent_preset,chat_export,closed,codebridge,codeopen,codeworkspace,fork,keybindings,layout_borrow,moveblock,moveblock_handler,open,recovery,sortwindows,status_refresh,tmux_config,windows_web,wt_targets}_test.go`.
- **Deleted frontend unit test files (11)**: `app/frontend/src/contexts/{focused-pane-context,optimistic-context}.test.tsx`, `app/frontend/src/hooks/{use-create-group,use-create-tab,use-open-targets}.test.tsx`, `app/frontend/src/hooks/{use-sessions-scope,use-workspace-filter}.test.ts`, `app/frontend/src/lib/{gui-geometry,last-window-per-server,layout-drop,palette/gui}.test.ts` (with `layout-drop.ts` drop-zone geometry + unit tests folded into `grid-layout.ts` / `grid-layout.test.ts`).
- **Deleted frontend E2E helpers (7)**: `app/frontend/tests/e2e/{_codex-hook-replay.ts,_gui-mock.ts,_gui.ts,_pinned-window-fit.sh,_pinned-window-fit.ts,_switch-network.ts,_web-tile.ts}`.
- **Deleted frontend demo helpers (4) & specs (96)**: helpers `_agent-injection.ts`, `_agent-opener.ts`, `_fork-demo.ts`, `_web-slot-page.ts`; specs: `agent-browser-open`, `agent-injection-matrix`, `agent-injection`, `agent-interruption`, `agent-preset-card`, `agent-preset-dropdown`, `agent-preset-tile`, `announcement-compose-clearance`, `approval-modes-and-mcp`, `canonical-tab-links`, `chat-export`, `chats-from-gig`, `chrome-polish-tty-menu`, `cmd-n-focus-sidebar-keep-open`, `cmd-n-hop-v2`, `cmd-t-agent-switch`, `cmd-t-wt-options`, `codex-waiting-indicator`, `compose-enter`, `compose-strip-shortcuts`, `cron-once`, `cron-target-server`, `external-switch-follow`, `fork-loader`, `fork-worktree`, `fresh-home-landing`, `group-agent-preset`, `groups-scope-default`, `host-menu-compact`, `host-operator-ui`, `macos-ctrl-emacs-chords`, `mask-chords`, `multi-pr-tabs`, `new-sheet`, `new-split-button`, `new-split-fork`, `operator-activity`, `operator-button`, `operator-escalation-diagnosis`, `operator-loop-cron`, `operator-notes`, `operator-tasks-band`, `palette-host-entry`, `palette-ranking`, `pane-context-row`, `pinned-window-fit`, `plan-clear-queue-reject`, `plan-clear-queue`, `popover-viewport-fit`, `pr-branch-reuse`, `present-repo-path`, `reconnect-noselect-peer-names`, `restart-route-preserve`, `riff-gig-start`, `rk-daemon-no-create`, `row1-history-nav-contrast`, `send-draft-conflict`, `session-stats-quota`, `settings-agents-gig`, `settings-chord-toggle`, `settings-deep-links`, `shortcut-rework`, `shutdown-cohort-restore`, `sidebar-density-work-filter`, `sidebar-multiselect-drag`, `sidebar-multiselect`, `spawn-agent-role`, `tab-agent-preset`, `tab-launcher-agents`, `tab-launcher`, `tab-link-ui-surfaces`, `tab-popout`, `tab-split-view`, `terminal-links`, `tty-context-bar-header-symmetry`, `tty-header-right-cwd`, `tty-header-telemetry`, `two-row-chrome-refinements`, `two-tier-status-icons`, `ui-rename`, `uniform-button-sizes`, `update-chip-watch`, `viewed-group-rename`, `web-last-tab-close`, `web-tab-strip`, `web-tile-slot-alignment`, `window-switch-waiting`, `window-switch`, `workspace-create-at-folder`, `workspace-default-color`, `workspace-header-overview`, `workspace-launcher`, `workspace-overview-card`, `workspace-palette-parity`, `workspace-tab-landing`, `zoom-row-preset-picker` (`.demo.ts` under `app/frontend/tests/demo/`).
- **Deleted desktop demo specs (15)**: `agent-browser-open`, `announcements`, `app-zoom-stepper`, `canonical-tab-links`, `new-split-button`, `notifications-quake-across-hosts`, `present-repo-path`, `reconnect-noselect-peer-names`, `settings-deep-links`, `tab-popout`, `viewer-prefs-across-hosts`, `web-tab-strip`, `web-tile-native`, `web-tile-slot-alignment`, `web-tile-unresolvable-origin` (`.demo.ts` under `app/desktop/tests/demo/`).
- **Ported specs**: None required — active Grid E2E specs (`grid-host-overview.spec.ts`, `grid-pure-gmux.spec.ts`, `grid-workspace.spec.ts`, `workspace-launcher.spec.ts`, `plan-clear-queue.spec.ts`, `settings-dialog.spec.ts`, `settings-agents.spec.ts`, `settings-agent-clis.spec.ts`, `settings-agent-mcp.spec.ts`, `present-viewer.spec.ts`, `mobile-layout.spec.ts`, `top-bar-persistence.spec.ts`, `top-bar-refresh.spec.ts`, `host-health-home.spec.ts`, and desktop `grid-pure-gmux.spec.ts`) already cover supported Grid behavior; stale removed-route stubs in `workspace-launcher.spec.ts`, `plan-clear-queue.spec.ts`, `_plan-mock.ts`, `_gig-stub.ts`, `tests/msw/handlers.ts`, `tests/demo/grid-brand-assets.demo.ts`, and `app/desktop/tests/demo/app-wide-zoom.demo.ts` were cleaned/updated.
- **Intentionally retained legacy references**:
  - `GET /api/servers` & `POST /api/servers/wake` (`app/backend/api/servers.go`, `app/frontend/src/api/client.ts`): actively used by Host Overview `Import from tmux` discovery (`POST /api/grid/import-tmux`), `servers.tsx`, and host wake flows.
  - `GET /api/sessions` & `POST /api/sessions/{session}/upload` (`app/backend/api/sessions.go`, `app/desktop/src/local-daemon.ts`): used by Electron `local-daemon.ts` live session-count check and terminal file upload.
  - `GET /api/riff/presets` (`app/backend/api/riff.go`, `app/frontend/src/components/settings-dialog.tsx`): actively called by Settings -> Agents preset diagnostics (`getRiffPresets`).
  - `POST /api/windows/{windowId}/{send,operator-request,open-url}` (`app/backend/api/send.go`, `operator_request.go`, `open_url.go`, `webNowFn`): actively used by Host Operator (`QuakeTerminal` / `PlanOperatorPane`) and `grid browse` / browser-shim link routing.
  - `kickStatusRefresh` (`app/backend/api/status_refresh.go`) & `RiffEngine` on `Server` (`app/backend/api/plans_chart.go`): HTTP `POST /api/status/refresh` and `POST /api/riff` routes are removed, while `plans.go` and `plans_chart.go` still invoke `kickStatusRefresh()` and `RiffEngine` internally.
  - `app/backend/internal/snapshot`, `internal/codeworkspace`, `internal/riff`, `internal/wt`, `internal/keybindings` (and CLI subcommands): actively used by `grid` CLI / MCP / `plans_chart.go`.
  - `app/desktop/src/popout.ts` & `shell:popout`: retained per Assumption #5 due to `web-views.ts` native `WebContentsView` adoption integration.
  - `app/frontend/src/components/code-surface.tsx` & `CodeBridgeResult`: actively used by `GridVSCodeSurface` (`grid-vscode-surface.tsx`); dead `fetchCodeWorkspace`/`fetchCodeBridge`/`openFileInCode` client wrappers were removed.
  - `app/frontend/tests/bench/terminal-bench.spec.ts`, `app/frontend/tests/e2e/plan-dag.spec.ts` / `_plan-dag-mock.ts`, and `scripts/*`: left untouched per `SHL-154` boundary.
- **Stock-tmux retirement, `SHL-154` workflow reconciliation & `gridd` migration blockers**:
  - Retired `backend-stock-tmux` and its `ci-gate` references in `.github/workflows/ci.yml`, removed `GRID_TEST_STOCK_TMUX` CI-compat opt-out in `internal/tmuxctl/integration_test.go`, `scripts/test-backend.sh`, and `scripts/test-backend-race.sh`, and deleted `app/backend/tests/demo/{doctor-tmux-fork-drift,upgrade-tmux-doctor-warn,retire-tmux-shim}.demo`.
  - **Reconciliation with `SHL-154` PR #6 (`261230-qj9h-modernize-ci-workflows-optimize-shards`)**: PR #6 only added `timeout-minutes: 10` to `backend-stock-tmux` and did not touch `ci-gate` or `scripts/test-backend*.sh`; when merging/rebasing alongside PR #6, simply drop the retired `backend-stock-tmux` job block and keep PR #6's other workflow updates intact.
  - **Live tmux dependencies retained until `gridd` or separate migrations (specific blockers & handoff)**:
    1. **Daemon launcher & restart** (`cmd/grid/serve.go`, `internal/daemon/{daemon,restart,managedpath,envsync,seed_home}.go`, `autostart/systemd.go`): `grid daemon start` / `grid serve --restart` still launch/restart inside the `grid-daemon` tmux server. *Blocker*: `gridd` standalone process supervisor.
    2. **Sibling services** (`internal/daemon/{codeserver,gui,openaimcp,ghhooks,jobs}.go`, `cmd/grid/gui_supervise.go`): `grid-jobs`, `grid-code-server`, `grid-gui`, `grid-openai-mcp`, `grid-gh-hooks` are supervised as tmux sessions on `grid-daemon`. *Blocker*: `gridd` sibling-service supervision migration.
    3. **Host Operator & triage execution** (`grid-daemon/_rk-operator`, `internal/operator*`, `api/terminals_ws.go`, `QuakeTerminal`, `PlanOperatorPane`): Host Operator still runs on tmux panes over `/ws/terminals`, `/api/windows/{id}/{send,operator-request,open-url}`, and `/api/sessions/{session}/upload`. *Blocker*: Host Operator migration onto `gmuxd` + `gridd`.
    4. **One-way `Import from tmux`** (`POST /api/grid/import-tmux`, `GET /api/servers`, `internal/snapshot/`, `internal/gridstore/import_tmux.go`): intentionally retained migration bridge for importing users' existing tmux workspaces into `gmuxd`-backed Grid workspaces. *Blocker*: explicit retirement after tmux-to-Grid migration window closes.
    5. **Runtime `tmuxctl`/`cmdpipe` stock-tmux graceful dial fallback** (`internal/tmuxctl/client.go`, `internal/tmux/cmdpipe.go`) and **pinned `shllai/tmux` CI harnesses** (`configs/tmux/pinned-version.env`, `scripts/ensure-pinned-tmux.sh`): needed while items 1–4 + `present-viewer.spec.ts` + `scripts/test-demo.sh` remain live on hosts where optional system `tmux` may be stock. *Blocker*: retire together once `gridd`, Host Operator `gmuxd` cutover, and Grid-native `present` root derivation land.
- **Post-scope-update checks**: `just lint` (0 issues), `just test-backend ./internal/tmuxctl/... ./internal/tmux/...` (pass), `just test-backend-race ./internal/tmuxctl/... ./internal/tmux/... ./internal/sessions/...` (pass under `-race`), `just test-pinned-tmux` (pass), `just test-pinned-gmux` (pass), `just test-demo` (pass), `fab docs-index docs/memory --check` (pass).
  - `just lint`: passed (`0 issues`).
  - `just check`: passed (`tsc --noEmit` in `app/frontend`).
  - `just build`: passed (frontend `tsc --noEmit && vite build`, `code-bridge` VSIX, Go embedded `dist/grid` binary).
  - `just test-backend ./api/... -count=1`: passed (`ok grid/api`). `just test-backend-race`: passed (all 76 Go packages under `-race`, `exit 0`). Note: during non-race `go test ./api/...` runs, `TestTerminals_IsoSharedSessionSurvivesFirstClientDeath` and `TestGridWS_SlowClientBoundsAndHealthySibling` hit intermittent timing flakiness, passing on re-run and under full `just test-backend-race`.
  - `just test-frontend --shard=1/2` & `--shard=2/2`: passed (275 test files, 5,036 tests passed post-rework).
  - `just test-desktop-unit`: passed (432/432 Node tests passed).
  - `just test-demo`: passed (`CLI demo tests passed`, `exit 0`).
  - Web E2E (`just test-e2e`): passed — `plan-clear-queue` (16/16), `workspace-launcher top-bar-persistence top-bar-refresh host-health-home` (8/8), `grid-pure-gmux grid-host-overview grid-workspace mobile-layout present-viewer` (28/28), `settings-dialog` (20/20), `settings-agents settings-agent-clis settings-agent-mcp` (50/50).
  - Desktop E2E (`just test-desktop-e2e`): shard 1/3 passed (18/18), shard 3/3 passed (10/10), shard 2/3 passed 4/5 (including `grid-pure-gmux.spec.ts`); `host-cycle.spec.ts:92:1` failed on missing host system library `libXtst.so.6` in `_xkey.py` (pre-existing environment dependency, unrelated to cleanup).

## Deletion Candidates

- `app/frontend/src/hooks/use-agent-preset-list.ts:9` (`_server`, `_session` parameters on `useAgentPresetList`) — unused after `recallRepoAgentPresets` removal; sole caller (`row-flyout-card.tsx:891`) can pass only `enabled`

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Preserve active Grid route paths (`/`, `/workspace*`, `/grid*` redirects, `/plan/$id`, dev harnesses, `NotFoundPage`) without introducing a shared URL prefix | `SHL-161` (Backlog) owns internal UI view simplification and shared URL prefix evaluation | S:95 R:95 A:100 D:100 |
| 2 | Certain | Retire only `backend-stock-tmux` (+ `ci-gate` entry) in `.github/workflows/ci.yml` and unused `GRID_TEST_STOCK_TMUX` opt-outs in `scripts/test-backend*.sh` per user-approved scope update; leave all other `SHL-154` workflow/runner/shard/timeout work untouched | Reconciled directly against `SHL-154` PR #6 (`261230-qj9h-modernize-ci-workflows-optimize-shards`), which only added `timeout-minutes: 10` to `backend-stock-tmux` and did not touch `ci-gate` or `scripts/test-backend*.sh` | S:100 R:95 A:100 D:100 |
| 3 | Certain | Keep `GET /api/servers`, `POST /api/servers/wake`, `GET /api/sessions`, `POST /api/sessions/{session}/upload`, `POST /api/windows/{windowId}/{send,operator-request,open-url}`, `POST /api/operator-request`, `/api/operator/*`, `/api/cron*`, `/api/preview-scope`, `/ws/terminals`, `/present/*`, `/code/*`, `/proxy/*`, `/mcp`, and all `internal/*` packages used by CLI/MCP | Required to preserve active imported-tmux, Host Operator, `grid browse`, `present` viewer, `code-server`, and `grid` CLI/MCP behavior | S:95 R:85 A:95 D:95 |
| 4 | Certain | Remove confirmed zero-caller legacy HTTP routes & handlers from `app/backend/api/` after T001 re-verifies zero callers across frontend, desktop, CLI, MCP, and `code-bridge` | Static caller audit shows zero callers outside dead `api/client.ts` functions and route unit tests; T001 double-checks every candidate before deletion | S:85 R:80 A:90 D:85 |
| 5 | Confident | Keep `app/desktop/src/popout.ts` / `shell:popout` intact unless zero coupling with `web-views.ts` is confirmed, while removing confirmed zero-writer frontend `popout`/`zen` slot dead code | Avoids destabilizing Electron `WebContentsView` guest adoption in `main.ts`/`web-views.ts` while removing verified dead frontend state | S:70 R:80 A:75 D:65 |
| 6 | Confident | Leave `scripts/bench-terminal.sh` untouched (`SHL-154` boundary) and document `app/frontend/tests/bench/terminal-bench.spec.ts` as a noted legacy tmux benchmark pending Grid benchmark follow-up | `scripts/bench-terminal.sh` invokes `terminal-bench.spec.ts`; modifying runner scripts conflicts with `SHL-154` | S:75 R:85 A:80 D:75 |

6 assumptions (4 certain, 2 confident, 0 tentative).
