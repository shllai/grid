# Plan: Port SHL-129 Dead Tmux UI/Xterm Pruning & Pure-gmux Qualification to Grid Main

**Change**: 261229-rh26-prune-tmux-ui-pure-gmux
**Intake**: `intake.md`

## Requirements

### Frontend: Dead Code Pruning

#### R1: Remove Unreachable Legacy Tmux UI Modules
The frontend source tree under `app/frontend/src/` SHALL remove all 152 unreachable legacy tmux UI components, contexts, hooks, stores, libs, and zero-caller `lib/palette/*` modules (along with their colocated `*.test.ts`/`*.test.tsx` unit tests) that are unreachable from `src/main.tsx`, `src/sw.ts`, and `src/viewer/main.ts`, while preserving exports still consumed by live Grid surfaces (`TtyOverflowMenu` and `TtyUsagePopover` in `minimal-terminal.tsx` consumed by `GridTerminalSurface`, `gui-surface.tsx` consumed by `GridGuiSurface`, `code-surface.tsx` consumed by `GridVscodeSurface`), pruning orphaned legacy CSS rules from `app/frontend/src/globals.css`, and updating remaining unit tests (`compose-strip.test.tsx`, `menu-occludes.test.tsx`, `minimal-terminal.test.tsx`, `settings-deep-link-controls.test.tsx`, `use-global-palette-actions.test.tsx`).

- **GIVEN** the pure Grid route table in `app/frontend/src/router.tsx` (`/`, `/workspace*`, `/grid*` redirects, `/plan/$id`, dev harnesses, and `NotFoundPage`)
- **WHEN** transitive import reachability is computed from `src/main.tsx`, `src/sw.ts`, and `src/viewer/main.ts`
- **THEN** zero orphaned legacy tmux UI source files remain under `app/frontend/src/`
- **AND** `just test-frontend`, `just build`, and `app/frontend` TypeScript compilation pass with zero broken imports.

### Frontend: Terminal Pruning

#### R2: Prune Dead Xterm.js Code Paths & Unused Addons While Preserving Host Operator Terminal
The frontend SHALL remove `@xterm/addon-search` and `@xterm/addon-progress` from `app/frontend/package.json` and `app/frontend/pnpm-lock.yaml`, remove dead xterm.js helper modules and branches (`lib/terminal-visibility.ts`, dead `SearchAddon` helpers in `lib/terminal-find.ts` retaining only `TERMINAL_FIND_OPEN_EVENT`, dead route-switch slide code in `lib/window-transition.ts`, stale `@xterm/addon-progress` reference in `lib/tty-progress.ts`), and prune unused legacy route/board/layout props from `TerminalClient` (`hideTmuxStatus`, `onSessionNotFound`, `onFocusReady`, `searchAddonRef`, `onGridChange`, `onProgressChange`, `switchReceiptSource`, `clearOnRide`, `scrollLocked`, `scrollback`, `isolate`, `hidden`, `registerFocus`) and its two callers (`QuakeTerminal`, `PlanOperatorPane`), while keeping `TerminalClient` + `@xterm/xterm` core addons (`fit`, `clipboard`, `web-links`, `unicode-graphemes`, `webgl`) + `RelayMux` functioning for Host Operator.

- **GIVEN** the singleton Host Operator window mounted inside `QuakeTerminal` or `PlanOperatorPane`
- **WHEN** the user opens the quake drawer or Plan Operator tab
- **THEN** `TerminalClient` connects over `RelayMux`, renders terminal output with transparent/opaque theme support, handles link hover/click, focus, resize, and reconnect without errors
- **AND** `@xterm/addon-search` and `@xterm/addon-progress` are absent from `app/frontend/package.json` and `app/frontend/pnpm-lock.yaml`.

### Frontend: Plan Sidebar

#### R3: Grid-Native Plans Sidebar Bind Popover
`PlansSection` (`app/frontend/src/components/sidebar/plans-section.tsx`) SHALL populate its `Bind existing` workspace picker from non-protected live Grid workspaces via `useOptionalGridWorkspace()` (falling back to lazy `fetchGridHost()` only when `gridWorkspace?.hostData` is absent, excluding `protected`, `DAEMON_SERVER`, and `_operator`), rather than reading legacy tmux `SessionContext.servers`.

- **GIVEN** an unbound Linear plan shown in `GridSidebar`'s `PlansSection` and at least one non-protected Grid workspace on the host (with zero non-infra tmux servers running)
- **WHEN** the user opens the plan's Bind popover in the sidebar
- **THEN** the popover lists the live Grid workspaces (without stale fallback entries once `gridWorkspace.hostData` is present) and clicking one binds the plan to that Grid workspace via `bindPlan`.

### Backend: CLI Diagnostics & Socket Probe

#### R4: Standalone Grid `gmux` Socket Probe & `grid doctor` (`gmuxd` Primary, `tmux` Optional)
`app/backend/internal/gmux/probe.go` SHALL expose read-only `CountActiveSockets(muxDir string) int` checking `<muxDir>/<mux_id>/gmux.sock` and skipping stale entries whose `<dir>/gmuxd.pid` fails `syscall.Kill(pid, 0)` with an error other than `syscall.EPERM`, without dialing or spawning daemons. `runDoctorChecks()` in `app/backend/cmd/grid/doctor.go` SHALL always run `gmuxdCheck()` first as the primary verdict-flipping check (probing `gmuxd` via `PATH`, bounded `5s` `exec.CommandContext` `gmuxd --version`, `gmux.CountActiveSockets(apphome.MuxDir())`, and `<GridDir>/state.db` store state; failing with a `shllai/gmux` / `scripts/ensure-pinned-gmux.sh` / `shll install gmux` hint when absent or `--version` fails) and SHALL treat `tmux` as optional/internal (`OK: true` with an optional/internal note whether present or absent; when absent, secondary tmux-only rows `tmux guard`, `ephemeral servers`, `legacy tmux options`, `tmux config`, and `locale` daemon probe degrade cleanly with `OK: true`). To coordinate cleanly with sibling port `SHL-165`, `linearDoctorCheck()` in `doctor.go` SHALL NOT be altered and all new `gmuxd`/optional-`tmux` doctor unit tests SHALL live in dedicated `app/backend/cmd/grid/doctor_gmux_test.go`.

- **GIVEN** standalone `grid doctor` on a host with `gmuxd` on `PATH` and without `tmux` on `PATH`
- **WHEN** `grid doctor` and `grid doctor --json` run
- **THEN** `gmuxd` appears first with `OK: true`, its version, active workspace daemon count, and store state (`store ok` / `store uninitialized`), `tmux` and tmux-only secondary rows report `OK: true` with optional/skipped notes, and the overall verdict is `ok: true` (exit 0).
- **GIVEN** standalone `grid doctor` on a host without `gmuxd` on `PATH` (or where `gmuxd --version` fails)
- **WHEN** `grid doctor` runs
- **THEN** `gmuxd` reports `[FAIL]` with a remediation hint referencing `shllai/gmux`, and the command exits 1.

### Backend & Frontend: Host Health

#### R5: Additive `/api/health` Runtime Capabilities & `SystemCard` Health Hierarchy
`GET /api/health` (`app/backend/api/health.go`) SHALL preserve `"product": buildid.Current().DesktopProductName` (`"Grid"`) and all existing fields, and SHALL additively include request-derived `"gmux"` (`HealthGmuxCapability`: `available`, `version?`, `running`) and `"tmux"` (`HealthTmuxCapability`: `available`, `version?`, `optional: true`) objects computed with bounded `2s` `exec.CommandContext` timeouts (reusing `internal/tmux` `tmux.CurrentVersion` for the tmux probe and `gmux.CountActiveSockets` for read-only socket enumeration, never spawning daemons or adding new HTTP routes). `app/frontend/src/api/client.ts` SHALL type `gmux?` and `tmux?` on `HealthResponse`. `HostOverviewPage` SHALL pass `hostData={hostData}` to `<SystemCard hostData={hostData} />`, and `SystemCard` (`app/frontend/src/components/system-card.tsx`) SHALL render `gmuxd` (`data-testid="system-card-gmux"`) as the primary runtime row above internal sibling-service rows (`jobs`, `code-server`), and render `tmux (optional)` (`data-testid="system-card-tmux"`) below them.

- **GIVEN** a running standalone Grid daemon serving `/` (`HostOverviewPage`)
- **WHEN** the user views the `Host Health` zone on `/`
- **THEN** `SystemCard` displays `gmuxd` (`data-testid="system-card-gmux"`) as the primary runtime row (with version, active daemon count, and Grid store state) above `jobs` and `code-server`, and displays `tmux (optional)` (`data-testid="system-card-tmux"`)
- **AND** `GET /api/health` returns `200` with `"product": "Grid"`, `"gmux"`, and `"tmux"` (`optional: true`) alongside all existing fields.

### Backend: Compatibility Invariant

#### R6: Preserve Required Backend Sibling-Supervision Helpers
Backend tmux packages and daemon sibling-supervision helpers (`grid-daemon`, `grid-code-server`, `grid-gui`, `rk-jobs`, `rk-openai-mcp`, `rk-gh-hooks`, `_rk-operator`, `/ws/terminals`, and `POST /api/grid/import-tmux`) SHALL remain intact and passing all backend tests.

- **GIVEN** the pruned standalone `shllai/grid` repository after porting SHL-129
- **WHEN** `just test-backend` and `-race` tests run on touched Go packages
- **THEN** daemon sibling supervision, Host Operator startup, `/ws/terminals`, and `import-tmux` tests all pass without regression.

### Testing & Qualification

#### R7: End-to-End Pure-gmux Qualification & `just demo` PR Evidence
The repository SHALL include pure-gmux Playwright web E2E (`app/frontend/tests/e2e/grid-pure-gmux.spec.ts` + shared `app/frontend/tests/e2e/_pure-gmux-plan-mock.ts`), Electron desktop shell E2E (`app/desktop/tests/e2e/grid-pure-gmux.spec.ts`), updated Host Health E2E specs (`host-health-home.spec.ts`, `host-system-card.spec.ts`), and `just demo` evidence specs (`app/backend/tests/demo/grid-doctor-health.demo`, `app/frontend/tests/demo/grid-pure-gmux.demo.ts`, `app/desktop/tests/demo/grid-pure-gmux.demo.ts`) using standalone `grid`/`gmuxd`/`Grid.app` identities, carrying Constitution § Test Intent Comments (`Proves:` / `Steps:` + file header), and full qualification (`just lint`, `just check`, `just test-backend` + `-race`, `just test-frontend`, `just test-demo`, `just build`, Playwright web E2E, desktop unit tests, Electron pure-gmux E2E, and `just demo` smoke checks) SHALL pass (with any host-missing optional binaries like `ffmpeg` or `libXtst.so.6` documented if skipped).

- **GIVEN** the isolated throwaway test rig (`just test-e2e`, Electron E2E, and `just demo`)
- **WHEN** the pure-gmux web E2E, Electron shell E2E, CLI demo, web desktop+mobile demo, and Electron shell demo execute
- **THEN** every test passes and produces clean transcripts/recordings for CLI, desktop, mobile, and (when host binaries permit) Electron shell.

### Non-Goals

- Migrating the singleton Host Operator (`_rk-operator` on `grid-daemon`) off tmux onto `gmuxd` — out of scope for SHL-166; `TerminalClient` stays trimmed solely for Host Operator.
- Removing backend `internal/tmux/` or `POST /api/grid/import-tmux` — explicitly preserved for sibling supervision and optional read-only tmux import.
- Re-introducing a dual-channel `ChannelGrid`/`ChannelStable` split removed in SHL-139.
- Modifying `linearDoctorCheck()` in `doctor.go` or `/api/plans*`/`/api/linear/auth/*`/frontmatter line 3 in `docs/memory/hexokit/api-and-sockets.md` (owned by sibling `SHL-165`).

### Design Decisions

#### Retain Trimmed `TerminalClient` for Host Operator Only
**Decision**: Keep `TerminalClient`, `RelayMux`, and 5 core `@xterm/xterm` addons (`fit`, `clipboard`, `web-links`, `unicode-graphemes`, `webgl`) solely for `QuakeTerminal` and `PlanOperatorPane`, while removing `@xterm/addon-search`, `@xterm/addon-progress`, `lib/terminal-visibility.ts`, `lib/window-transition.ts`, and all dead route/board/layout xterm props.
**Why**: Both `QuakeTerminal` and `PlanOperatorPane` connect to the singleton Host Operator tmux window on `grid-daemon`, which remains on the daemon sibling socket while workspace tabs run natively on `gmuxd` (`GridTerminal`). Pruning dead addons and branches shrinks the xterm footprint without breaking Host Operator.
**Rejected**: Deleting `terminal-client.tsx` and `@xterm/xterm` entirely — breaks `QuakeTerminal` and `PlanOperatorPane` while Host Operator stays on `grid-daemon`.
*Introduced by*: 261229-rh26-prune-tmux-ui-pure-gmux

#### Standalone `gmuxd`-Primary Doctor & Additive `/api/health` Capabilities
**Decision**: Always run `gmuxd` first as the primary verdict-flipping check in `grid doctor` while treating `tmux` (and tmux-only secondary checks when `tmux` is absent) as optional `OK: true`, and expose request-derived `gmux` + `tmux` (`optional: true`) capabilities additively on `GET /api/health` using `gmux.CountActiveSockets` and `tmux.CurrentVersion` under a `2s` timeout.
**Why**: Standalone Grid (`shllai/grid`) has no dual-channel split after SHL-139; deriving capabilities per request without spawning daemons or adding new routes satisfies Constitution II and IV, and delegating the tmux probe to `internal/tmux` respects `code-quality.md`'s single-tmux-layer rule.
**Rejected**: Porting `hexokit`'s `ChannelGrid`/`ChannelStable` conditional (dead code in standalone Grid) or adding a dedicated `/api/health/runtime` endpoint (violates Constitution IV).
*Introduced by*: 261229-rh26-prune-tmux-ui-pure-gmux

## Tasks

### Phase 1: Frontend Dead Code & Xterm Pruning

- [x] T001 Delete the 152 unreachable legacy tmux UI components, contexts, hooks, stores, libs, and zero-caller `lib/palette/*` modules (plus colocated `*.test.ts`/`*.test.tsx` files) under `app/frontend/src/` matching commit `d58d48727`, prune unused `MinimalTerminalHeading` from `app/frontend/src/components/minimal-terminal.tsx` (preserving `TtyOverflowMenu` and `TtyUsagePopover`), prune orphaned CSS rules from `app/frontend/src/globals.css`, update affected unit tests (`compose-strip.test.tsx`, `menu-occludes.test.tsx`, `minimal-terminal.test.tsx`, `settings-deep-link-controls.test.tsx`, `use-global-palette-actions.test.tsx`), and verify transitive import reachability from `src/main.tsx`, `src/sw.ts`, and `src/viewer/main.ts` leaves zero orphaned legacy tmux UI modules <!-- R1 -->
- [x] T002 Remove `@xterm/addon-search` and `@xterm/addon-progress` from `app/frontend/package.json` and `app/frontend/pnpm-lock.yaml`, trim `app/frontend/src/lib/terminal-find.ts` (+ `terminal-find.test.ts`) to retain only `TERMINAL_FIND_OPEN_EVENT`, update `app/frontend/src/lib/tty-progress.ts` comment, prune dead legacy route/board/layout props and branches from `app/frontend/src/components/terminal-client.tsx` (+ `terminal-client.test.tsx`), and remove `registerFocus={false}` from `app/frontend/src/components/quake-terminal.tsx` and `app/frontend/src/components/plan/plan-operator-pane.tsx` <!-- R2 -->
- [x] T003 [P] Update `app/frontend/src/components/sidebar/plans-section.tsx` and `app/frontend/src/components/sidebar/plans-section.test.tsx` so the `Bind existing` popover sources non-protected live Grid workspaces from `useOptionalGridWorkspace()` (falling back to lazy `fetchGridHost()` only when `gridWorkspace?.hostData` is absent) instead of legacy tmux `SessionContext.servers` <!-- R3 -->

### Phase 2: Backend & Host Health (`gmuxd` Primary, `tmux` Optional)

- [x] T004 [P] Add read-only socket probe `app/backend/internal/gmux/probe.go` (`CountActiveSockets` checking `gmux.sock` and `gmuxd.pid` liveness) and unit tests in `app/backend/internal/gmux/probe_test.go` <!-- R4, R5 -->
- [x] T005 Update `app/backend/cmd/grid/doctor.go` to add injectable seams (`gmuxdLookPathFn`, `gmuxdVersionFn`, `gmuxdMuxDirFn`, `gridStoreDirFn`, `tmuxRealFindFn`) and `gmuxdCheck()` running first as the primary verdict-flipping check while making `tmux` and tmux-only secondary checks optional `OK: true` (leaving `linearDoctorCheck()` untouched for `SHL-165`), add dedicated unit tests in `app/backend/cmd/grid/doctor_gmux_test.go`, and adjust any existing `app/backend/cmd/grid/doctor_test.go` assertions only if required by optional `tmux` <!-- R4, R6 -->
- [x] T006 Update `app/backend/api/health.go` and `app/backend/api/health_test.go` to additively return request-derived `"gmux"` (`HealthGmuxCapability` via `gmux.CountActiveSockets` + bounded `2s` `gmuxd --version`) and `"tmux"` (`HealthTmuxCapability` via `tmux.CurrentVersion` under `2s` timeout with `Optional: true`) alongside `"product": "Grid"`, preserving all existing fields and backend sibling-supervision helpers <!-- R5, R6 -->
- [x] T007 Update `app/frontend/src/api/client.ts`, `app/frontend/src/components/system-card.tsx`, `app/frontend/src/components/host-overview-page.tsx`, `app/frontend/src/components/system-card.test.tsx`, `app/frontend/src/components/host-overview-page.test.tsx`, `app/frontend/tests/e2e/host-system-card.spec.ts`, and `app/frontend/tests/e2e/host-health-home.spec.ts` to type `HealthResponse.gmux`/`tmux` and render `gmuxd` (`data-testid="system-card-gmux"`) as the primary runtime row and `tmux (optional)` (`data-testid="system-card-tmux"`) in the `Host Health` zone <!-- R5 -->

### Phase 3: End-to-End Pure-gmux Qualification & `just demo` Specs

- [x] T008 Add shared mock `app/frontend/tests/e2e/_pure-gmux-plan-mock.ts` and web Playwright E2E spec `app/frontend/tests/e2e/grid-pure-gmux.spec.ts` (with Constitution `Proves:`/`Steps:` JSDoc comments and file header) exercising `/` Host Health (`gmuxd` primary, `tmux` optional) → create Grid workspace → live `GridTerminal` over `gmuxd` + mixed-surface split (`GridWebviewSurface` loopback stub) → Plan DAG `Chart in Tab` → pure-gmux Grid workspace tab focus and `PlansSection` Bind popover <!-- R7 -->
- [x] T009 [P] Add Electron desktop shell E2E spec `app/desktop/tests/e2e/grid-pure-gmux.spec.ts` (with `Proves:`/`Steps:` JSDoc comments and file header) exercising Host Health → create Grid workspace → live `GridTerminal` over `gmuxd` + native `WebContentsView` mixed surface → Plan DAG `Chart in Tab` → pure-gmux Grid tab, plus `just demo` specs: `app/backend/tests/demo/grid-doctor-health.demo`, `app/frontend/tests/demo/grid-pure-gmux.demo.ts`, and `app/desktop/tests/demo/grid-pure-gmux.demo.ts` <!-- R7 -->

### Phase 4: Full Qualification

- [x] T010 Run full local qualification and fix any regressions: `just lint`, `just check`, `just test-backend` (+ `-race` on `./api/...`, `./cmd/grid/...`, `./internal/gmux/...`), `just test-frontend`, `just test-demo`, `just build`, Playwright web E2E (`host-health-home`, `host-system-card`, `grid-pure-gmux`), desktop unit tests (`pnpm --dir app/desktop run compile && pnpm --dir app/desktop test`), Electron pure-gmux E2E (`grid-pure-gmux`), and smoke-run `just demo grid-doctor-health` and `just demo grid-pure-gmux` (documenting any host-missing optional binaries such as `ffmpeg` or `libXtst.so.6` if skipped) <!-- R1, R2, R3, R4, R5, R6, R7 -->

## Execution Order

- T001 blocks T002 (both modify `app/frontend/` and shared tests; clear dead modules first, then update `package.json`/lockfile and `TerminalClient`).
- T004 blocks T005 and T006 (both `doctor.go` and `api/health.go` call `gmux.CountActiveSockets`).
- T003 and T004 are independent and parallelizable alongside T001–T002.
- T006 blocks T007 (frontend `HealthResponse` and `SystemCard` depend on `/api/health`'s `gmux` & `tmux` fields).
- T007 blocks T008 and T009 (E2E and demo specs assert `system-card-gmux` and `system-card-tmux`).
- T001–T009 block T010 (full qualification runs after all implementation, tests, and demo specs are in place).

## Acceptance

### Functional Completeness

- [x] A-001 R1: Zero unreachable legacy tmux UI source/test files remain under `app/frontend/src/`, while `TtyOverflowMenu`, `TtyUsagePopover`, `GuiSurface`, and `CodeSurface` remain intact for live Grid surfaces. *(verified: 152 dead files removed; transitive import reachability from `main.tsx`/`sw.ts`/`viewer/main.ts` leaves only Vitest `test-setup.ts`; `TtyOverflowMenu`, `TtyUsagePopover`, `GuiSurface`, and `CodeSurface` intact)*
- [x] A-002 R2: `@xterm/addon-search` and `@xterm/addon-progress` are absent from `app/frontend/package.json` and `app/frontend/pnpm-lock.yaml`, `terminal-visibility.ts` and dead `terminal-client.tsx` / `terminal-find.ts` / `window-transition.ts` paths are pruned, and `QuakeTerminal` and `PlanOperatorPane` continue rendering Host Operator cleanly. *(verified: lockfile + `package.json` diff, `terminal-client.tsx`/`terminal-find.ts` trimmed, `registerFocus={false}` removed from callers, Vitest suite green)*
- [x] A-003 R3: `PlansSection`'s `Bind existing` popover lists non-protected live Grid workspaces from `GridWorkspaceContext` (falling back to `fetchGridHost()` only when `hostData` is absent) and binds plans without relying on tmux `SessionContext.servers`. *(verified: `plans-section.tsx` diff, `plans-section.test.tsx`, and live `grid-pure-gmux.spec.ts`)*
- [x] A-004 R4: `gmux.CountActiveSockets` counts live `gmux.sock` directories read-only (skipping stale `gmuxd.pid` entries), and `grid doctor` runs `gmuxd` first as the primary verdict-flipping check while treating `tmux` and tmux-only secondary checks (when `tmux` is absent) as optional `OK: true`, with `linearDoctorCheck()` untouched and new doctor tests in `app/backend/cmd/grid/doctor_gmux_test.go`. *(verified: `probe.go`, `doctor.go` diff confirms `linearDoctorCheck()` untouched, `doctor_gmux_test.go` passes under `-race`)*
- [x] A-005 R5: `GET /api/health` preserves `"product": "Grid"` and additively returns request-derived `gmux` (`available`, `version?`, `running`) and `tmux` (`available`, `version?`, `optional: true`) capabilities, and `SystemCard` in `HostOverviewPage`'s `Host Health` zone renders `gmuxd` (`data-testid="system-card-gmux"`) above sibling service rows and `tmux (optional)` (`data-testid="system-card-tmux"`). *(verified: `health.go`, `client.ts`, `host-overview-page.tsx`, `system-card.tsx`, unit + E2E tests)*
- [x] A-006 R6: Backend tmux sibling-supervision helpers (`grid-daemon`, `grid-code-server`, `grid-gui`, `rk-jobs`, `rk-openai-mcp`, `rk-gh-hooks`, `_rk-operator`), `/ws/terminals`, and `POST /api/grid/import-tmux` remain intact and passing. *(verified: `just test-backend` and `-race` on `./api/...`, `./cmd/grid/...`, `./internal/gmux/...`)*
- [x] A-007 R7: Web Playwright E2E (`app/frontend/tests/e2e/grid-pure-gmux.spec.ts` + `_pure-gmux-plan-mock.ts`), Electron shell E2E (`app/desktop/tests/e2e/grid-pure-gmux.spec.ts`), and `just demo` specs (`grid-doctor-health.demo`, `grid-pure-gmux.demo.ts` web + shell) exist using standalone `grid`/`gmuxd`/`Grid.app` identities and pass end-to-end. *(verified: `just test-e2e` 12/12, `just test-desktop-e2e` 1/1, `just demo grid-doctor-health`, `.demo/` web desktop+mobile recordings)*

### Behavioral Correctness

- [x] A-008 R4: Unit tests in `app/backend/internal/gmux/probe_test.go` and `app/backend/cmd/grid/doctor_gmux_test.go` verify `grid doctor` passes with `gmuxd` present and `tmux` absent, fails with `gmuxd` absent or `--version` failing (with a `shllai/gmux` hint), and reports `0` active daemons cleanly when `MuxDir()` is absent. *(verified: `just test-backend-race ./cmd/grid/... ./internal/gmux/...`)*
- [x] A-009 R5: Unit tests in `app/backend/api/health_test.go` and `app/frontend/src/components/system-card.test.tsx` plus Playwright E2E `host-system-card.spec.ts` / `host-health-home.spec.ts` verify `gmuxd`-primary and `tmux`-optional health rendering on desktop and mobile. *(verified: unit tests + 12/12 Playwright E2E)*
- [x] A-010 R3: Unit tests in `app/frontend/src/components/sidebar/plans-section.test.tsx` verify Grid workspace listing, non-stale fallback behavior, and plan binding with empty tmux `SessionContext.servers`. *(verified: `just test-frontend`)*

### Removal Verification

- [x] A-011 R1: Deleted legacy tmux UI components/hooks/libs/palette modules and colocated tests have zero dangling imports or references across `app/frontend/`, `app/desktop/`, and `app/backend/`. *(verified: `rg` sweep across all 152 deleted basenames + `just check` + `just build`)*
- [x] A-012 R2: `@xterm/addon-search`, `@xterm/addon-progress`, `lib/terminal-visibility.ts`, and `lib/window-transition.ts` have zero remaining references across `app/frontend/`. *(verified: zero code/import/dependency references; only 2 pre-existing historical comments in untouched `window-view.ts` and `compose-draft-store.ts`)*

### Scenario Coverage

- [x] A-013 R7: Local qualification passes: `just lint`, `just check`, `just test-backend` (including `-race` on `./api/...`, `./cmd/grid/...`, `./internal/gmux/...`), `just test-frontend`, `just test-demo`, `just build`, relevant web Playwright E2E (`host-health-home`, `host-system-card`, `grid-pure-gmux`), desktop unit tests, and Electron pure-gmux E2E. *(verified: all green; untouched `TestTerminals_IsoSharedSessionSurvivesFirstClientDeath` and `layout-drop.test.ts` passed on isolated reruns after heavy-load timeouts; desktop unit tests 432/432 under `umask 022`)*
- [x] A-014 R7: `just demo` produces clean transcripts/recordings for `grid-doctor-health` (CLI) and `grid-pure-gmux` (web desktop + mobile, and Electron shell when host binaries permit; any host-missing optional binary documented). *(verified: `.demo/grid-doctor-health-cli.md`, `.demo/grid-pure-gmux-desktop.webm`, `.demo/grid-pure-gmux-mobile.webm`; Electron shell video recording host-blocked due to missing `ffmpeg`, live Electron E2E passed under `xvfb-run`)*

### Edge Cases & Error Handling

- [x] A-015 R4: When `gmuxd` is missing or errors on `--version`, `grid doctor` exits 1 with an actionable `shllai/gmux` hint; when `apphome.MuxDir()` or `<GridDir>/state.db` does not exist yet, `gmuxdCheck()` reports `0 active workspace daemon(s)` and `store uninitialized` with `OK: true`. *(verified: `doctor_gmux_test.go` + `grid-doctor-health.demo`)*
- [x] A-016 R5: When `gmuxd` is unavailable or `hostData.store_state` is non-`"ok"`, `SystemCard` renders the degraded state (`text-signal-yellow`) clearly without crashing `HostOverviewPage`. *(verified: `system-card.tsx` + `system-card.test.tsx`)*

### Code Quality

- [x] A-017 Process execution & tmux layering: All new Go subprocess calls use `exec.CommandContext` with explicit argument slices and bounded timeouts (Constitution I), tmux version probing delegates to `internal/tmux` (`tmux.CurrentVersion`), and new doctor checks use injectable seams with zero real execs in unit tests. *(verified: `health.go`, `doctor.go`, `doctor_gmux_test.go`)*
- [x] A-018 Type narrowing & anti-patterns: Frontend edits use type narrowing over `as` casts, introduce no client polling (`setInterval`), add no new HTTP routes (Constitution IV), and contain no comment narration or PR/change-ID citations in code comments. *(verified: diff audit across `app/frontend/src/` and `app/`)*
- [x] A-019 Test intent comments: Every new or modified Playwright `test()` in `app/frontend/tests/e2e/` and `app/desktop/tests/e2e/` carries a `Proves:` / `Steps:` JSDoc block and file-header setup comment per Constitution § Test Intent Comments. *(verified: `grid-pure-gmux.spec.ts` web + desktop, `host-health-home.spec.ts`, `host-system-card.spec.ts`)*

## Notes

- Source reference commit: `d58d4872798a4f989370b5671dfe81b2219e4991` in `/home/ubuntu/code/shllai/hexokit` (read-only; never modify `/home/ubuntu/code/shllai/hexokit`).
- Shared-file boundaries with sibling `SHL-165`: do not alter `linearDoctorCheck()` in `app/backend/cmd/grid/doctor.go`; place new doctor tests in `app/backend/cmd/grid/doctor_gmux_test.go`; in `docs/memory/hexokit/api-and-sockets.md` edit only the `/api/health` row and append the EOF Design Decision.

## Deletion Candidates

- `app/frontend/src/contexts/focused-terminal-context.tsx` (and `focused-terminal-context.test.tsx`, plus `<FocusedTerminalProvider>` wrappers in `app.tsx` / `terminal-client.test.tsx`) — removing `registerFocus`/`useFocusedTerminal` from `TerminalClient` leaves zero production callers of `setFocused`; only `compose-strip.tsx` still reads `useOptionalFocusedTerminal()`.
- `app/frontend/tests/demo/tty-context-bar-header-symmetry.demo.ts` — historical demo spec referencing the removed `TerminalHeading` and legacy `/$server/$window` routes.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Standalone Grid has no dual-channel split: `grid doctor` always runs `gmuxd` primary and `tmux` optional, and `GET /api/health` always emits `gmux` + `tmux` (`optional: true`) alongside `"product": "Grid"` | Explicitly required by SHL-166 issue brief and verified in `app/backend/internal/buildid/buildid.go` | S:95 R:90 A:100 D:100 |
| 2 | Certain | `probeHealthTmux` in `app/backend/api/health.go` delegates to `tmux.CurrentVersion(probeCtx)` from `grid/internal/tmux` instead of calling `exec.CommandContext` on `tmux` directly | Reuses the existing `internal/tmux` helper per `fab/project/code-quality.md` while keeping the `2s` bounded context timeout | S:85 R:95 A:95 D:90 |
| 3 | Certain | `PlansSection` merges `fetchedGridWorkspaces` only when `!gridWorkspace?.hostData` | Avoids showing stale deleted workspaces once live `GridWorkspaceContext` data arrives | S:85 R:95 A:95 D:90 |
| 4 | Certain | `gmux.CountActiveSockets` inspects `gmux.sock` and `gmuxd.pid` under `apphome.MuxDir()` read-only | Verified in `app/backend/internal/gridstore/*_test.go` and `scripts/test-e2e.sh` | S:90 R:95 A:100 D:100 |
| 5 | Certain | New doctor unit tests live in `app/backend/cmd/grid/doctor_gmux_test.go` and `linearDoctorCheck()` stays untouched | Mandated by SHL-166 Shared-Edit Coordination with sibling `SHL-165` | S:100 R:95 A:100 D:100 |

5 assumptions (5 certain, 0 confident, 0 tentative).
