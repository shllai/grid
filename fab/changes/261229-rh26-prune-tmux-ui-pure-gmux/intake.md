# Intake: Port SHL-129 Dead Tmux UI/Xterm Pruning & Pure-gmux Qualification to Grid Main

**Change**: 261229-rh26-prune-tmux-ui-pure-gmux
**Created**: 2026-12-29

## Origin

Initiated from Linear Plan Machine issue **SHL-166** (project *Pure HexoMux hexokit-grid*, `6b716d6d3be3`, authority `deliver`, merge mode `merge-auto`, base branch `main`, repo `shllai/grid`) via `/fab-new` one-shot dispatch.

> **Issue Brief: SHL-166 — PG12 · Port SHL-129 (#1579) dead tmux UI/xterm pruning & pure-gmux qualification to grid/main**
>
> Port **SHL-129** (`shllai/hexokit#1579`, commit `d58d4872798a4f989370b5671dfe81b2219e4991` on `hexokit:grid` after fork point `9201ff638`) onto standalone `shllai/grid` branch `main` (`5ac15ac76`).
>
> Inspect the source commit directly from `/home/ubuntu/code/shllai/hexokit` (`git -C /home/ubuntu/code/shllai/hexokit show d58d4872798a4f989370b5671dfe81b2219e4991`). Do NOT modify `/home/ubuntu/code/shllai/hexokit` or its worktrees. Work only in the fresh `shllai/grid` worktree targeting `shllai/grid:main`.

Key decisions carried forward from the SHL-166 brief and verified against `shllai/grid` (`5ac15ac76`):
- Follow SHL-139 standalone Grid + `gmux` conventions: Go module `grid`, CLI under `app/backend/cmd/grid/`, package `app/backend/internal/gmux/`, binary `grid`, `gmuxd` (`gmux.sock` / `gmuxd.pid`), `Grid.app`, no dual-channel `ChannelGrid`/`ChannelStable` split.
- Preserve sibling-file coordination boundaries with `SHL-165` across `app/backend/cmd/grid/doctor.go`, `app/backend/cmd/grid/doctor_gmux_test.go` (dedicated test file), and `docs/memory/hexokit/api-and-sockets.md`.

## Why

Standalone `shllai/grid` forked from `hexokit:grid` at `9201ff638` and completed its brand/runtime cutover in SHL-139 (`5ac15ac76`), immediately before SHL-129 (`d58d48727`) landed on `hexokit:grid`. As a result, `shllai/grid:main` still carries four regressions/gaps that SHL-129 resolved:

1. **~30,000 lines of unreachable legacy tmux UI/xterm dead code** (152 source and test files across `bottom-bar`, `iframe-window`, `gui-toolbar*`, `open-button`, `sidebar/agent-preset-*`, `sidebar/marker-pad`, `terminal-visibility.ts`, `window-transition.ts`, legacy `lib/palette/*`, etc.) plus two unused xterm packages (`@xterm/addon-search`, `@xterm/addon-progress`) remain in `app/frontend/`, bloating maintenance surface, type-check time, and dependency audit footprint.
2. **Stale `tmux`-primary health and doctor diagnostics**: `grid doctor` still fails when `tmux` is absent and does not probe `gmuxd` or the Grid SQLite store; `GET /api/health` does not expose `gmux` or `tmux` capabilities; and `SystemCard` on `/` does not surface `gmuxd` primary runtime status or optional `tmux` status.
3. **Broken `PlansSection` Bind popover on pure Grid**: `PlansSection` still reads tmux `servers` from `useSessionContext()` instead of live Grid workspaces from `useOptionalGridWorkspace()` / `fetchGridHost()`, leaving the Bind picker empty on pure-gmux hosts with no legacy tmux workspaces.
4. **Missing pure-gmux end-to-end qualification and PR-evidence demos**: `shllai/grid:main` lacks the web E2E, Electron desktop shell E2E, and CLI/web/shell `just demo` specs proving full pure-gmux workflows (`/` Host Health → Grid workspace → `<GridTerminal>` over `gmuxd` → mixed-surface splits / native `WebContentsView` → Plan DAG `Chart in Tab`).

Porting SHL-129 cleanly onto standalone `shllai/grid:main`—replacing `hexomux` with `gmux` and dropping the obsolete dual-channel `ChannelGrid`/`ChannelStable` conditionals removed in SHL-139—completes Grid's pure-gmux pruning and qualification without polluting `grid` with legacy dual-channel complexity.

## What Changes

### 1. Backend: `gmux` Read-Only Socket Probe (`app/backend/internal/gmux/`)

Add `app/backend/internal/gmux/probe.go` and `app/backend/internal/gmux/probe_test.go`:

- `CountActiveSockets(muxDir string) int`:
  - Read-only enumeration of `<muxDir>/<mux_id>/` subdirectories (never dials or spawns any daemon; missing or empty `muxDir` returns `0`).
  - Checks for `<dir>/gmux.sock` via `os.Stat`.
  - When `<dir>/gmuxd.pid` exists and parses to a positive integer PID, probes liveness with `syscall.Kill(pid, 0)`: skips stale entries on any error other than `syscall.EPERM`; counts entries with a live PID or absent PID file.
- Unit tests in `probe_test.go` covering missing directory, live PID (`os.Getpid()`), socket without PID file, stale PID (`99999999`), and empty directory without socket.

### 2. Backend: Request-Derived `gmux` & `tmux` Capabilities on `GET /api/health`

Update `app/backend/api/health.go` and `app/backend/api/health_test.go`:

- Preserve existing `"product": buildid.Current().DesktopProductName` (`"Grid"`) and all existing fields (`status`, `hostname`, `tunnel`, `os`, optional `sshHost`/`sshUser`/`instanceName`/`instanceColor`/`canonicalUrl`/`version`).
- Add request-derived capability structs and test seams (`probeHealthGmuxFn`, `probeHealthTmuxFn`, bounded by `healthProbeTimeout = 2 * time.Second`):
  ```go
  type HealthGmuxCapability struct {
      Available bool   `json:"available"`
      Version   string `json:"version,omitempty"`
      Running   int    `json:"running"`
  }

  type HealthTmuxCapability struct {
      Available bool   `json:"available"`
      Version   string `json:"version,omitempty"`
      Optional  bool   `json:"optional"`
  }
  ```
- `probeHealthGmux(ctx)`: reads `apphome.MuxDir()` → `gmux.CountActiveSockets(muxDir)` (read-only, never spawns), looks up `gmuxd` via `exec.LookPath("gmuxd")`, runs `exec.CommandContext(probeCtx, bin, "--version").Output()` with a 2 s timeout, and returns `{Available, Version, Running}`.
- `probeHealthTmux(ctx)`: looks up `tmux` via `exec.LookPath("tmux")`, runs `exec.CommandContext(probeCtx, bin, "-V").Output()` with a 2 s timeout, and always sets `Optional: true` (standalone Grid has no dual-channel split).
- Emit `"gmux": probeHealthGmuxFn(r.Context())` and `"tmux": probeHealthTmuxFn(r.Context())` on every `GET /api/health` response.
- Add `TestHealthEndpointRuntimeCapabilities` in `app/backend/api/health_test.go` testing both stubbed `gmux`+`tmux` responses and real read-only socket counting under `XDG_STATE_HOME/<HomeName>/mux/ws_1/gmux.sock` with `tmux.optional == true`.

### 3. Backend: `grid doctor` Makes `gmuxd` Primary and `tmux` Optional

Update `app/backend/cmd/grid/doctor.go` and add `app/backend/cmd/grid/doctor_gmux_test.go` (plus minimal adjustment to `app/backend/cmd/grid/doctor_test.go` only if an existing test asserts tmux-absence failure):

- Add test seams:
  ```go
  var (
      gmuxdLookPathFn = exec.LookPath
      gmuxdVersionFn  = probeGmuxdVersion
      gmuxdMuxDirFn   = apphome.MuxDir
      gridStoreDirFn  = apphome.GridDir
      tmuxRealFindFn  = findRealTmux
  )
  ```
- Add `probeGmuxdVersion(ctx, bin)` (`exec.CommandContext` with `5 * time.Second` timeout running `gmuxd --version`), `probeGridStoreNote()` (`<GridDir>/state.db` → `"store ok"`, `"store uninitialized"`, or error note), and `gmuxdCheck() doctorCheck`:
  - Always primary on standalone Grid (no `gridMode` parameter or `ChannelGrid`/`ChannelStable` branch).
  - Missing `gmuxd`: `OK: false`, `Hint: "install gmuxd from shllai/gmux (`scripts/ensure-pinned-gmux.sh` or `shll install gmux`) and ensure it is on PATH"`.
  - Failed `gmuxd --version`: `OK: false`, `failLabel: "gmuxd"`, `Hint: fmt.Sprintf("gmuxd --version failed (%v) — reinstall from shllai/gmux", verErr)`.
  - Present & healthy: `OK: true`, `Note: fmt.Sprintf("%s (primary; %d active workspace daemon(s); %s)", ver, running, storeNote)`.
- Update `runDoctorChecks()` ordering and degradation:
  1. Run `gmuxdCheck()` **first** as a verdict-flipping check (`if !gm.OK { report.OK = false }`).
  2. Probe `tmux` via `tmuxRealFindFn(os.Getenv("PATH"), "")`:
     - Absent → `doctorCheck{Name: "tmux", OK: true, Note: "not installed (optional — internal sibling services & tmux import)"}` (never sets `report.OK = false`).
     - Present → `tmuxVersionCheck()` with `" (optional — internal sibling services & tmux import)"` appended to its `Note` (preserving backend tmux sibling-supervision helpers `grid-daemon`, `grid-code-server`, `grid-gui`, `import-tmux`).
  3. When `!tmuxPresent`, secondary tmux-only checks degrade cleanly with `OK: true` and skip notes:
     - `tmux guard`: `OK: true, Note: "skipped (tmux optional and not installed)"`
     - `ephemeral servers`: `OK: true, Note: "skipped (tmux optional and not installed)"`
     - `legacy tmux options`: `OK: true, Note: "skipped (tmux optional and not installed)"`
     - `tmux config`: `OK: true, Note: "skipped (tmux optional and not installed)"`
     - `locale`: pass no-op daemon probe `func(context.Context) (map[string]string, error) { return nil, nil }` so the process locale is still reported without invoking tmux.
- **Sibling-port coordination (`SHL-165`)**:
  - Do NOT alter `linearDoctorCheck()` in `app/backend/cmd/grid/doctor.go`.
  - Put all new `gmuxd`-primary / `tmux`-optional doctor unit tests in dedicated `app/backend/cmd/grid/doctor_gmux_test.go` (do not append at EOF of `doctor_test.go`). Only adjust existing `doctor_test.go` lines if strictly required by `gmuxd`-primary / optional-`tmux` semantics (e.g., if `TestDoctorCommand` or `TestDoctorJSONToStdoutErrEmpty` assumes tmux failure).

### 4. Frontend: Prune Dead Legacy Tmux UI/Xterm Modules & Dependencies

Port the exact pruning set from `d58d48727`:

- **Remove unused xterm dependencies**: drop `@xterm/addon-search` and `@xterm/addon-progress` from `app/frontend/package.json` and update `app/frontend/pnpm-lock.yaml`.
- **Delete the 152 unreachable legacy tmux UI source & test files** (verified all 152 exist in `shllai/grid:main` today):
  - Components: `bottom-bar.{tsx,test.tsx}`, `braille-snake.tsx`, `breadcrumb-dropdown.{tsx,test.tsx}`, `clock-spinner.tsx`, `desktop-shell/key-hint-pill.tsx`, `gui-geometry-prompt.{tsx,test.tsx}`, `gui-send-key-prompt.{tsx,test.tsx}`, `gui-toolbar-menu.{tsx,test.tsx}`, `gui-toolbar.{tsx,test.tsx}`, `iframe-window.{tsx,test.tsx,stub-engine.test.tsx}`, `layout-chip.tsx`, `open-app-icons.tsx`, `open-button.{tsx,test.tsx}`, `operator-compose-dialog.{tsx,test.tsx}`, `popout-states.{tsx,test.tsx}`, `server-watched-zone/{index,watched-zone}.{tsx,test.tsx}`, `session-name-prompt.{tsx,test.tsx}`, `sidebar/agent-preset-card.tsx`, `sidebar/agent-preset-chooser.{tsx,test.tsx}`, `sidebar/marker-pad.{tsx,test.tsx}`, `spawn-agent-dialog.{tsx,test.tsx}`, `star-twinkle.tsx`, `surface-placeholder.{tsx,test.tsx}`, `theme-selector.{tsx,test.tsx}`, `waiting-badge.tsx`, `window-note-prompt.{tsx,test.tsx}`, `marker.{tsx,test.ts}`.
  - Contexts & stores: `contexts/server-dialogs-context.{tsx,test.tsx}`, `store/selection-store.{ts,test.ts}`.
  - Hooks: `use-browser-title.{ts,test.ts}`, `use-code-workspace.{ts,test.tsx}`, `use-dialog-state.{ts,test.tsx}`, `use-fork-window.{ts,test.tsx}`, `use-optimistic-action.{ts,test.ts}`, `use-popout.{ts,test.ts}`, `use-recently-closed.{ts,test.ts}`, `use-server-reorder.{ts,test.ts}`, `use-sessions.ts`, `use-split-pane.{ts,test.tsx}`, `use-window-rename.ts`, `use-workspace-colors.{ts,test.ts}`.
  - Libs & dead palette modules: `code-folder-latch`, `crumb-collapse`, `gui-send-key`, `gui-toolbar-fold`, `initial-landing`, `navigation`, `open-in-app`, `operator-request`, `popout`, `right-panel`, `selection`, `sidebar-split`, `switch-overlay`, `terminal-visibility`, `tile-chord`, `web-capture`, `web-tab-ladder`, `window-cycle`, `window-transition`, `zen-mode`, and legacy `lib/palette/{agent-nav,agent-preset,code,cron,data-table,fork,layout,move,open,recovery,selection,server-adopt,server-color,server-kill,server-protect,sort,status-refresh,web-engine,web-tabs,zen}` (+ colocated tests).
- **Trim `TerminalClient` (`app/frontend/src/components/terminal-client.tsx` + `terminal-client.test.tsx`)** for singleton Host Operator use only (`QuakeTerminal` and `PlanOperatorPane`):
  - Keep props `{ sessionName, windowId, server, wsRef, focusRef?, transparent? }`.
  - Remove dead props/code paths: `hideTmuxStatus`, `onSessionNotFound`, `onFocusReady`, `searchAddonRef`, `onGridChange`, `onProgressChange`, `switchReceiptSource`, `clearOnRide`, `scrollLocked`, `scrollback`, `isolate`, `hidden`, `registerFocus`, `ViewerFitAddon`, `SearchAddon`, `ProgressAddon`, `installTerminalVisibilityShim`, `notifyFirstWrite`, and `useFocusedTerminal`.
  - Remove `registerFocus={false}` prop from `QuakeTerminal` (`quake-terminal.tsx`) and `PlanOperatorPane` (`plan/plan-operator-pane.tsx`).
- **Trim related modules & CSS**:
  - `app/frontend/src/components/minimal-terminal.tsx` (+ `minimal-terminal.test.tsx`): prune unused `MinimalTerminalHeading` while retaining `TtyOverflowMenu` and `TtyUsagePopover` used by Grid terminal surfaces.
  - `app/frontend/src/lib/terminal-find.ts` (+ `terminal-find.test.ts`): retain only `TERMINAL_FIND_OPEN_EVENT` (`"terminal-find:open"`), removing `@xterm/addon-search` helpers (`buildSearchOptions`, `runFind`, `TERMINAL_FIND_SCOPE_NOTE`).
  - `app/frontend/src/lib/tty-progress.ts`: update comment referencing removed `@xterm/addon-progress`.
  - `app/frontend/src/globals.css`: remove orphaned CSS rules for deleted legacy tmux UI (`bottom-bar`, `window-transition`, `marker-pad`, etc.).
  - Update affected unit tests (`compose-strip.test.tsx`, `menu-occludes.test.tsx`, `settings-deep-link-controls.test.tsx`, `use-global-palette-actions.test.tsx`) to drop references to deleted modules.

### 5. Frontend: `PlansSection` Bind Popover & Host Health (`gmuxd` Primary, `tmux` Optional)

- **`PlansSection` (`app/frontend/src/components/sidebar/plans-section.tsx` + `plans-section.test.tsx`)**:
  - Replace `useSessionContext()` (`servers`) with `useOptionalGridWorkspace()` + lazy `fetchGridHost()` fallback when an unbound plan exists and `gridWorkspace?.hostData` is absent.
  - Deduplicate non-protected live Grid workspaces (`!ws.protected && ws.slug !== DAEMON_SERVER && ws.slug !== "_operator"`) into `{ name: string }[]` so the Bind popover lists Grid workspaces cleanly on pure-gmux hosts.
- **API Client (`app/frontend/src/api/client.ts`)**:
  - Add `HealthGmuxCapability` (`{ available: boolean; version?: string; running: number }`) and `HealthTmuxCapability` (`{ available: boolean; version?: string; optional: boolean }`) and optional `gmux?: HealthGmuxCapability` / `tmux?: HealthTmuxCapability` fields to `HealthResponse`.
- **`SystemCard` & `HostOverviewPage` (`app/frontend/src/components/system-card.tsx`, `system-card.test.tsx`, `host-overview-page.tsx`, `host-overview-page.test.tsx`)**:
  - Pass `hostData={hostData}` from `HostOverviewPage` to `<SystemCard hostData={hostData} />`.
  - Fetch `getHealth()` in `SystemCard` and render:
    - Primary `gmuxd` row (`data-testid="system-card-gmux"`): label `gmuxd`, value formatting version (stripping leading `gmuxd version `), `<N> active`, and `store ok` / `store <state>` from `hostData?.store_state`; yellow degraded highlight when `!health.gmux.available` or store degraded, accent-green otherwise.
    - Existing sibling service rows (`jobs`, `code-server`).
    - Optional `tmux` row (`data-testid="system-card-tmux"`): label `tmux (optional)`, value `<version> · internal services` when available, `not installed · optional` when unavailable, or `optional · internal services` before health resolves.

### 6. Qualification: E2E Tests & `just demo` Specs (Pure-gmux Identities)

Port and adapt all E2E and demo specs from `d58d48727` using standalone `grid` / `gmuxd` / `Grid.app` identities:

- **Existing Web E2E updates**:
  - `app/frontend/tests/e2e/host-health-home.spec.ts` and `app/frontend/tests/e2e/host-system-card.spec.ts`: verify `system-card-gmux` (`gmuxd`) and `system-card-tmux` (`tmux (optional)`).
- **New Web E2E + Shared Plan Mock**:
  - `app/frontend/tests/e2e/_pure-gmux-plan-mock.ts`: shared Plan Machine mock + `cleanGridWorkspaces` + loopback HTTP webview stub.
  - `app/frontend/tests/e2e/grid-pure-gmux.spec.ts`: full pure-gmux Playwright web E2E with Test Intent Comments (`Proves:` + `Steps:` + file header) covering Host Health (`gmuxd` primary, `tmux` optional), Grid workspace + live `<GridTerminal>` over `gmuxd`, mixed-surface split + webview, Plan DAG `Chart in Tab` → Grid workspace tab, and `PlansSection` Bind popover listing Grid workspaces.
- **New Desktop Shell E2E**:
  - `app/desktop/tests/e2e/grid-pure-gmux.spec.ts`: Electron desktop shell E2E with Test Intent Comments covering `/` Host Health, live `<GridTerminal>` over `gmuxd`, mixed-surface split with native `WebContentsView` guest, and Plan `Chart in Tab`.
- **New `just demo` Specs (PR Evidence)**:
  - `app/backend/tests/demo/grid-doctor-health.demo`: CLI transcript capturing `grid doctor` and `grid doctor --json` with a stand-in `gmuxd` binary (passing with `gmuxd` primary and `tmux` optional) and without `gmuxd` (failing with `shllai/gmux` hint).
  - `app/frontend/tests/demo/grid-pure-gmux.demo.ts`: web demo (desktop + mobile viewports).
  - `app/desktop/tests/demo/grid-pure-gmux.demo.ts`: Electron desktop shell demo under private Xvfb.

### 7. Memory Documentation Updates (`docs/memory/hexokit/`)

Retain existing `docs/memory/hexokit/` paths and update the 7 affected memory files with standalone `grid`/`gmuxd` facts:
- `docs/memory/hexokit/api-and-sockets.md`: **ONLY** update the `/api/health` table row (line ~35) to document `"product"`, `"gmux"`, and `"tmux"` capability fields, and append the `### Additive gmux and tmux runtime capabilities on GET /api/health` Design Decision at EOF. Do NOT touch frontmatter line 3, `/api/plans*`, or `/api/linear/auth/*` rows (owned by sibling `SHL-165`).
- `docs/memory/hexokit/architecture/cli.md`: document `grid doctor`'s `gmuxd`-primary and `tmux`-optional verdict and Design Decision.
- `docs/memory/hexokit/architecture/testing.md`: document `grid-doctor-health.demo` and `grid-pure-gmux` (web + desktop shell) demo specs.
- `docs/memory/hexokit/ui/index.md`, `docs/memory/hexokit/ui/routes-and-shell.md`, `docs/memory/hexokit/ui/sidebar.md`, `docs/memory/hexokit/ui/terminal.md`: document pruned legacy tmux UI/xterm modules, trimmed Host Operator-only `TerminalClient`, `PlansSection` Grid workspace Bind popover, and `SystemCard` `gmuxd`/`tmux (optional)` rows.

## Affected Memory

- `hexokit/api-and-sockets`: (modify) Update `/api/health` row for additive `gmux`/`tmux` capabilities and append Design Decision at EOF (strictly scoped for `SHL-165` coordination)
- `hexokit/architecture/cli`: (modify) Document `grid doctor` `gmuxd`-primary / `tmux`-optional check behavior and Design Decision
- `hexokit/architecture/testing`: (modify) Document `grid-doctor-health.demo` and `grid-pure-gmux` web/shell demos
- `hexokit/ui/index`: (modify) Update `sidebar` and `terminal` descriptions after pruning legacy tmux UI/xterm modules
- `hexokit/ui/routes-and-shell`: (modify) Update `/` HOST HEALTH `SystemCard` description, `content` grid routing summary, and `FocusedTerminalContext` producer note
- `hexokit/ui/sidebar`: (modify) Update `PlansSection` Bind popover source (Grid workspaces) and remove pruned `agent-preset-*`/`marker-pad`/`selection-store` entries
- `hexokit/ui/terminal`: (modify) Document trimmed `TerminalClient` (Host Operator only), removed `@xterm/addon-search`/`@xterm/addon-progress`/`terminal-visibility.ts`, and Design Decision

## Impact

- **Backend Go (`grid` module)**: `app/backend/internal/gmux/` (new `probe.go` + `probe_test.go`), `app/backend/api/` (`health.go`, `health_test.go`), `app/backend/cmd/grid/` (`doctor.go`, new `doctor_gmux_test.go`, minimal adjustment in `doctor_test.go` if needed), `app/backend/tests/demo/grid-doctor-health.demo`.
- **Frontend SPA (`app/frontend/`)**: `package.json`, `pnpm-lock.yaml`, `src/api/client.ts`, `src/globals.css`, `src/components/{host-overview-page,minimal-terminal,quake-terminal,system-card,terminal-client,plan/plan-operator-pane,sidebar/plans-section}.tsx`, `src/lib/{terminal-find,tty-progress}.ts`, deletion of 152 unreachable legacy tmux UI/test files, updated unit tests, updated `host-health-home`/`host-system-card` E2E specs, new `_pure-gmux-plan-mock.ts`, `grid-pure-gmux.spec.ts`, and `grid-pure-gmux.demo.ts`.
- **Desktop Shell (`app/desktop/`)**: new `tests/e2e/grid-pure-gmux.spec.ts` and `tests/demo/grid-pure-gmux.demo.ts`.
- **Docs (`docs/memory/hexokit/`)**: 7 memory files updated.
- **Verification**: `just lint`, `just check`, `just test-backend` (+ `-race` on `./api/...`, `./cmd/grid/...`, `./internal/gmux/...`), `just test-frontend`, `just test-demo`, `just build`, Playwright web E2E (`host-health-home`, `host-system-card`, `grid-pure-gmux`), desktop unit tests, Electron pure-gmux E2E (`grid-pure-gmux`), and Before/After `just demo` (`grid-doctor-health` and `grid-pure-gmux`). Rebase onto latest `origin/main` before merging to coexist cleanly with sibling ports (`SHL-165`, `SHL-140`).

## Open Questions

None — all scope items, standalone Grid/`gmux` adaptations, and sibling-file coordination constraints are fully specified in the SHL-166 issue brief and source commit `d58d4872798a4f989370b5671dfe81b2219e4991`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Standalone Grid has no dual-channel split: `grid doctor` always checks `gmuxd` first as primary and treats `tmux` as optional, and `GET /api/health` always emits `gmux` + `tmux` (`optional: true`) alongside `"product": "Grid"` | Explicitly required by SHL-166 issue brief and confirmed in `app/backend/internal/buildid/buildid.go` (single `gridProfile`, no `Channel` enum) | S:95 R:90 A:100 D:100 |
| 2 | Certain | `gmux.CountActiveSockets` inspects `<muxDir>/<mux_id>/gmux.sock` and `<muxDir>/<mux_id>/gmuxd.pid` read-only | Verified against `app/backend/internal/gridstore/*_test.go`, `app/backend/internal/apphome/apphome.go` (`MuxDir`), and `scripts/test-e2e.sh` | S:90 R:95 A:100 D:100 |
| 3 | Certain | Coordinate shared files with sibling `SHL-165`: place new doctor tests in `doctor_gmux_test.go`, leave `linearDoctorCheck()` untouched in `doctor.go`, and limit `api-and-sockets.md` edits to the `/api/health` row and EOF Design Decision | Explicitly mandated by SHL-166 Shared-Edit Coordination section | S:100 R:95 A:100 D:100 |
| 4 | Certain | Keep trimmed `TerminalClient`, `RelayMux`, and 5 core `@xterm/*` addons (`fit`, `clipboard`, `web-links`, `unicode-graphemes`, `webgl`) strictly for `QuakeTerminal` and `PlanOperatorPane`, while pruning `@xterm/addon-search`, `@xterm/addon-progress`, and the 152 dead tmux UI/test files | Explicitly specified in SHL-166 Scope item 2 and verified against source commit `d58d48727` and current `shllai/grid` tree | S:95 R:85 A:95 D:100 |
| 5 | Certain | Rename frontend test IDs, health fields, and E2E/demo filenames from `hexomux` to `gmux` (`system-card-gmux`, `gmuxd`, `health.gmux`, `_pure-gmux-plan-mock.ts`, `grid-pure-gmux.spec.ts`, `grid-pure-gmux.demo.ts`) | Matches SHL-139 standalone Grid + `gmux` conventions and SHL-166 Scope items 1 & 3 (`grid-pure-gmux.spec.ts`, `grid-pure-gmux.demo.ts`) | S:90 R:85 A:90 D:90 |
| 6 | Certain | `grid doctor` remediation hint on missing/failing `gmuxd` references `shllai/gmux`, `scripts/ensure-pinned-gmux.sh`, and `shll install gmux` | Explicitly specified in SHL-166 Scope item 1 | S:90 R:95 A:90 D:90 |
| 7 | Certain | Update memory docs in-place under `docs/memory/hexokit/` rather than renaming the memory domain directory | Explicitly specified in SHL-166 Scope item 3 ("keep current directory path in `shllai/grid`") | S:95 R:95 A:95 D:95 |

7 assumptions (7 certain, 0 confident, 0 tentative, 0 unresolved).
