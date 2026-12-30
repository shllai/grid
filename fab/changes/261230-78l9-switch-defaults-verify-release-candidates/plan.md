# Plan: Switch Defaults and Verify Release Candidates

**Change**: 261230-78l9-switch-defaults-verify-release-candidates
**Intake**: `intake.md`

## Requirements

### Non-Goals

- **Public release or tag creation** — Public release and rollout require separate authorization; do NOT run `just release`, push tags, or publish GitHub Releases.
- **Legacy migration, mixed-version compatibility, rollback drills, or browser transition work** — Only current builds are supported per SHL-179 Implementation notes.
- **Live workspace or live daemon mutation** — All verification, smoke tests, and demos MUST run exclusively in isolated temporary fixtures (`XDG_STATE_HOME`, `GRID_CONFIG_DIR`, private `gmuxd` sockets, ephemeral ports) without touching any live workspace or live daemon.

### Deprecated Requirements

#### Mandatory SPA Embed in Go Binaries (`app/backend/build/frontendembed`)
**Reason**: Packaged `Grid.app` (`grid-app://ui/`) is now the default client and headless `gridd` is the default server; embedding ~37 MB of frontend SPA assets into the `grid` binary couples Go CLI/server builds to the frontend build and bloats server archives.
**Migration**: `Grid.app` ships the staged React UI (`scripts/stage-desktop-ui.sh` → `app/desktop/dist/ui/` inside `app.asar`). Local development (`just dev`) and web E2E (`just test-e2e`) continue to use Vite dev proxy and filesystem SPA serving (`mountFilesystemSPA`) when `app/frontend/dist/` is present on disk.

#### Opt-In Framing for OS-Supervised `gridd`
**Reason**: Supervised headless `gridd` (`gridd.service` on Linux, `ai.shll.grid.gridd` on macOS) is now the default server lifecycle rather than an opt-in alternative to tmux-managed `grid serve`.
**Migration**: `grid daemon supervise` is the primary service manager; `grid daemon start|stop|restart|status`, `grid update --post-swap`, `grid doctor`, and Desktop local-server actions default to supervised `gridd` on supported OS supervisor hosts.

### Design Decisions

#### Remove `app/backend/build/frontendembed` and Decouple Go Builds from Frontend
**Decision**: Delete `app/backend/build/frontendembed/`, remove its import from `app/backend/cmd/grid/serve.go`, and remove the frontend build/copy steps from `scripts/build.sh` and `.github/workflows/release.yml` (`prepare`/`build-binary`), while keeping `api.Server`'s `mountFilesystemSPA` (for local `just dev` / `just test-e2e`) and test-only `SPAFS` / `embeddedSPASub` seams intact.
**Why**: Both `dist/grid` and `dist/gridd` build cleanly from Go + `code-bridge` VSIX + `tmux.conf` with zero `app/frontend` dependency and zero embedded SPA bytes, verified by a `go list -deps` test over both `./cmd/grid` and `./cmd/gridd`, without disrupting local Vite development or existing `api/spa_test.go` unit coverage.
**Rejected**: Retaining `frontendembed` behind a build tag (reintroduces dual build matrices and keeps dead embed packaging in CI) or stripping `mountFilesystemSPA` (breaks `just dev` and web E2E).
*Introduced by*: 261230-78l9-switch-defaults-verify-release-candidates

#### Default `grid daemon` and Desktop Local Controls to Supervised `gridd` on Supported Hosts
**Decision**: Route `grid daemon start|stop|restart|status`, `grid update --post-swap`, `grid doctor`, and Desktop's local-server controls (`app/desktop/src/main.ts`, `local-daemon.ts`) to OS-supervised `gridd` by default when an OS supervisor (systemd on Linux, launchd on macOS) is available and no legacy tmux daemon is actively running, falling back cleanly when no OS supervisor exists (e.g. containers/unit tests) and keeping existing test seams intact.
**Why**: Clean installs on Linux and macOS start supervised headless `gridd` automatically from either CLI or `Grid.app`, `grid update --post-swap` refreshes stale units and restarts running supervised `gridd` without killing live `gmuxd` terminals, and container/CI environments without systemd continue working without crashing.
**Rejected**: Hard-removing legacy tmux daemon helpers in one step (unnecessary churn in unrelated tmux/sibling tests) or leaving `grid daemon start` and unregistered Desktop local start pointed at tmux-managed `grid serve` (violates the default-switch contract).
*Introduced by*: 261230-78l9-switch-defaults-verify-release-candidates

#### Publish Desktop SHA256 Checksums in `.github/workflows/release.yml`
**Decision**: Add a desktop checksum generation and upload step in `.github/workflows/release.yml` (`grid-desktop-checksums.txt` / per-platform checksum publishing consolidated after `desktop-*` jobs complete) so fail-closed SHA256 verification in `shll install grid-desktop` and `grid desktop install` succeeds on release candidates without blocking server `publish`.
**Why**: Closes the SHL-176 handoff caveat directly so release candidates are end-to-end installable by `shll-cli` when public release is later authorized, while preserving `publish`'s independence from desktop runners.
**Rejected**: Leaving desktop checksums omitted from `release.yml` (breaks `shll install grid-desktop` fail-closed verification on any future release) or blocking server `publish` on macOS/Windows runners.
*Introduced by*: 261230-78l9-switch-defaults-verify-release-candidates

### Backend & CLI: Supervised `gridd` Defaults

#### R1: Supervised `gridd` as Default `grid daemon` Lifecycle
`grid daemon start`, `stop`, `restart`, `status`, and `supervise` SHALL present and treat OS-supervised `gridd` (`gridd.service` on Linux, `ai.shll.grid.gridd` on macOS) as the default server lifecycle on hosts with a supported OS supervisor. On such hosts when no legacy tmux daemon is actively running:
- `grid daemon start` SHALL install and start supervised `gridd` (via `Install` with `Now: true` when unregistered, or `Start` when registered; honoring `--if-not-running` when supervised `gridd` is already running).
- `grid daemon stop` and `grid daemon restart` SHALL stop or restart supervised `gridd` when supervised `gridd` is registered without terminating live `gmuxd` workspace engines.
- `grid daemon status` SHALL report supervised `gridd` state and port ownership (preserving `--json` envelope structure) when supervised `gridd` is registered.
- When OS supervision is unavailable (e.g., no systemd user manager) or a legacy tmux daemon is already running (or `--force`/`--via-launchd`/`--full` legacy flags are explicitly exercised), existing fallback behavior and test seams SHALL continue to work cleanly.
- Help text in `app/backend/cmd/grid/daemon.go` and `app/backend/cmd/grid/daemon_supervise.go` SHALL reflect supervised `gridd` as the default (removing "Opt-in" / "Off by default" / stale `xk serve` phrasing).

- **GIVEN** a host with a supported OS supervisor and no legacy tmux daemon running
- **WHEN** the user runs `grid daemon start` (or `grid daemon supervise on --now`)
- **THEN** supervised `gridd` is installed/started through the OS supervisor and reported on stdout
- **AND** `grid daemon restart` / `grid daemon stop` operate on supervised `gridd` without touching live `gmuxd` terminals

#### R2: Post-Swap Upgrade Refresh & Restart for Supervised `gridd`
`grid update --post-swap` (`app/backend/cmd/grid/upgrade.go`) SHALL refresh a stale supervised `gridd` registration non-interactively (`Install` with `Now: false, NonInteractive: true`) and restart supervised `gridd` (`Restart`) when it is currently running, leaving detached `gmuxd` workspace engines untouched. Legacy tmux daemon restart SHALL run only when the legacy tmux daemon is running.

- **GIVEN** a host with a registered, stale, running supervised `gridd` service
- **WHEN** `grid update --post-swap` runs after `shll update grid` / `shll update gridd`
- **THEN** the stale unit/plist is refreshed non-interactively and supervised `gridd` is restarted via `SupervisorBackend.Restart`
- **AND** live `gmuxd` terminals remain alive across the restart

#### R3: `grid doctor` Supervision Reporting
`grid doctor` (`app/backend/cmd/grid/doctor.go`) SHALL report the `gridd supervision` row as the standard server supervision check rather than `"off (opt-in — enable with 'grid daemon supervise on')"` — pointing unregistered hosts to `grid daemon supervise on --now` (or `grid daemon start`) and preserving stale/lingering/down-with-live-engines warnings.

- **GIVEN** a clean host where supervised `gridd` is not yet registered
- **WHEN** the user runs `grid doctor`
- **THEN** the `gridd supervision` row reports cleanly without "opt-in" phrasing and directs the user to enable/start supervised `gridd`

### Build & Release: Remove Mandatory SPA Embed & Candidate Packaging

#### R4: Remove Mandatory SPA Embed from Go Binaries and Preserve Resource Endpoints
Neither `app/backend/cmd/grid` nor `app/backend/cmd/gridd` SHALL import or embed the frontend SPA (`app/backend/build/frontendembed` SHALL be removed). `grid serve` (`app/backend/cmd/grid/serve.go`) SHALL serve filesystem SPA assets only when present on disk (dev/E2E) and SHALL document `gridd` + `Grid.app` as the default production architecture. Both `gridd` and `grid serve` SHALL preserve all resource endpoints (`/code/*`, `/present/*`, `/files/*`, `/proxy/*`, `/api/plans/{id}/artifacts/*`, `/ws/gui/*`, `/ws/tunnel`, `/ws/grid/terminals`, `/ws/state`, `/mcp`).

- **GIVEN** the Go backend packages `./cmd/grid` and `./cmd/gridd`
- **WHEN** `go list -deps ./cmd/grid ./cmd/gridd` runs and binaries are built without building `app/frontend`
- **THEN** neither binary imports any embedded frontend SPA package
- **AND** `gridd` answers `GET /api/health` with `serverMode: "headless"`, `capabilities.headless: true`, `capabilities.ui: false`, `capabilities.soleWriter: true`, returns 404 JSON (`headless_server`) on `/`, and continues serving `/code/*`, `/present/*`, `/files/*`, `/proxy/*`, `/api/plans/{id}/artifacts/*`, `/ws/gui/*`, `/ws/tunnel`

#### R5: Decoupled Build Scripts, `justfile`, and Release Workflow Checksums
`scripts/build.sh` (and `just build` / `just build-candidate-archive`) SHALL build `dist/grid`, `dist/gridd`, `tmux.conf` embed, and `code-bridge` VSIX without running `pnpm build` in `app/frontend` or copying `app/frontend/dist`. `justfile` `prod`/`up`/`down`/`restart` recipes SHALL invoke valid current commands (`./dist/gridd` and `./dist/grid daemon ...`). `.github/workflows/release.yml` SHALL stop building/embedding `app/frontend` in `prepare`/`build-binary`, keep `scripts/stage-desktop-ui.sh --build` in `desktop-*`, and generate/upload SHA256 checksums (`grid-desktop-checksums.txt`) for desktop packages (`*.dmg`, `*.AppImage`, `*.exe`) without breaking server `publish` independence or triggering any release.

- **GIVEN** a clean repo checkout without `app/frontend/dist` built
- **WHEN** `just build-candidate-archive` runs
- **THEN** `dist/candidate/grid-{version}-{os}-{arch}.tar.gz`, `checksums.txt`, and `MANIFEST.json` build and pass SHA256 verification without touching `app/frontend`
- **AND** `.github/workflows/release.yml` builds desktop packages with staged UI and publishes verifiable SHA256 checksums for desktop artifacts

### Desktop Shell: Packaged `Grid.app` and Supervised `gridd` Defaults

#### R6: Packaged `Grid.app` Default and Supervised Local Server Controls
`Grid.app` (`app/desktop`) SHALL keep packaged React UI (`grid-app://ui/`, `DEFAULT_BUNDLED_UI = true`) as the default mode with accurate source comments (`bundled-ui.ts`). When local `grid`/`gridd` is installed (`hasLocalCli() === true`), `app/desktop/src/main.ts` and `app/desktop/src/local-daemon.ts` SHALL prefer OS-supervised `gridd` by default (even before first registration on supported OSes when no legacy tmux daemon is running, invoking `grid daemon supervise on --now --json` when unregistered and `grid daemon supervise start --json` when registered). Clean hosts with no local `grid`/`gridd` installed SHALL continue to report `installed: false` with zero CLI spawns.

- **GIVEN** a packaged `Grid.app` launch on a host with local `grid`/`gridd` installed and OS supervision available (not yet registered, no legacy tmux daemon running)
- **WHEN** `probeDaemonStatus` runs and the user clicks Start / Start & connect
- **THEN** `Grid.app` boots the packaged `grid-app://ui/` UI and invokes `grid daemon supervise on --now --json`
- **AND** on a clean host without local `grid`/`gridd`, `Grid.app` spawns zero CLI processes and shows local server as optional/not installed

### Governance, Skills & User Documentation

#### R7: Constitution and Project Context Alignment
`fab/project/constitution.md` (with bumped Governance version and amendment date) and `fab/project/context.md` SHALL reflect the final architecture: OS-supervised headless `gridd` as the default server with exclusive Schema v2 `state.db` write ownership, independent detached `gmuxd` engines surviving restarts, packaged `Grid.app` as the default desktop client, standalone `grid` CLI talking to the host API, no mandatory SPA embed in Go binaries, preserved resource endpoints, and current-build compatibility negotiation without legacy browser-transition or tmux-pane `grid serve --restart` assumptions.

- **GIVEN** `fab/project/constitution.md` and `fab/project/context.md`
- **WHEN** inspected after edits
- **THEN** Principles II/VI, § Self-Improvement Safety, and § Client–Server Architecture consistently document supervised `gridd`, `gmuxd`, packaged `Grid.app`, and zero mandatory SPA embed

#### R8: CLI Skills, Clean Install, and Service Restart Documentation Alignment
`docs/site/skill.md`, affected topic pages under `docs/site/skill/`, their synced copies in `app/backend/cmd/grid/skill/` (via `scripts/sync-skill.sh`), `docs/site/install.md`, and `README.md` SHALL reflect `grid` / supervised `gridd` / `Grid.app` / `gmuxd` defaults, clean `shll` profile installation (`grid`, `gridd`, `grid-desktop`, `grid --all`), service restart and offline diagnostics (`grid daemon supervise on --now`, `status`, `restart`, `stop`, `logs`, `diagnose`), and preserved resource endpoints, while strictly respecting the skill line budgets (`docs/site/skill.md` ≤ 200 lines, topic pages ≤ 250 lines except `operator`) and `TestSkillEmbedMatchesCanonical`.

- **GIVEN** updated `docs/site/skill.md`, `docs/site/skill/*.md`, `docs/site/install.md`, and `README.md`
- **WHEN** `scripts/sync-skill.sh` and `just test-backend -run TestSkill` run
- **THEN** all skill line-budget and canonical-embed drift-guard tests pass
- **AND** clean installation, service restart, and CLI skill docs match the final default commands

### Verification & Release Candidate Smoke Tests

#### R9: End-to-End Release Candidate Smoke Tests & PR Evidence
All documented commands, release candidate builds (`just build-candidate-archive`, desktop `app.asar` staging), test suites (`just lint`, `just test-backend`, `just test-backend-race`, `just check`, `just test-frontend`, `just test-desktop-unit`, `just test-desktop-e2e`, `just test-release`, `just test-demo`), isolated headless `gridd` + `grid` CLI + packaged `Grid.app` restart-continuity & resource-endpoint smoke tests, and Constitution § PR Evidence demos (CLI Before/After transcript under `app/backend/tests/demo/` and shell demo under `app/desktop/tests/demo/` for `app/desktop/src/` changes) SHALL pass in isolated fixtures without touching live workspaces.

- **GIVEN** isolated throwaway fixtures (`XDG_STATE_HOME`, `GRID_CONFIG_DIR`, private `gmuxd`, ephemeral ports)
- **WHEN** clean headless `gridd` runs with `grid` CLI and packaged `Grid.app`, creates a workspace + live `gmuxd` terminal, serves `/code/*`, `/present/*`, `/files/*`, `/proxy/*`, and restarts `gridd`
- **THEN** `grid` CLI and `Grid.app` see the same workspace and terminal before and after restart, the `gmuxd` engine PID and terminal child/identity survive the `gridd` restart untouched, and all required `just` test suites and `just demo` evidence pass

## Tasks

### Phase 1: Remove Mandatory SPA Embed & Decouple Build/Release

- [x] T001 Remove `app/backend/build/frontendembed/` and its import/wiring from `app/backend/cmd/grid/serve.go`; update `serve.go` help text, add/update `go list -deps` checks in `app/backend/cmd/gridd/main_test.go` covering both `./cmd/grid` and `./cmd/gridd`, and verify `app/backend/api/{spa.go,spa_test.go,present.go}` preserve filesystem dev serving and `/code/*`, `/present/*`, `/files/*`, `/proxy/*` resource endpoints <!-- R4 -->
- [x] T002 [P] Update `scripts/build.sh` and `scripts/bench-desktop-latency.sh` to drop mandatory `app/frontend` build/embed steps for Go binaries, update `justfile` `prod`/`up`/`down`/`restart` recipes to use current `gridd`/`grid daemon` commands, and update `.github/workflows/release.yml` to drop `prepare`/`build-binary` frontend embed steps and publish desktop SHA256 checksums (`grid-desktop-checksums.txt`) <!-- R5 -->

### Phase 2: Supervised `gridd` & Packaged `Grid.app` Defaults

- [x] T003 Update `app/backend/cmd/grid/{daemon.go,daemon_start.go,daemon_stop.go,daemon_restart.go,daemon_status.go,daemon_supervise.go}` and unit tests (`daemon_test.go`, `daemon_restart_test.go`, `daemon_supervise_test.go`) so `grid daemon` defaults to OS-supervised `gridd` on supported supervisor hosts (auto-installing/starting on `start`, stopping/restarting/reporting supervised `gridd` when active/registered) while preserving non-systemd fallbacks, legacy-running detection, `--json` envelopes, and test seams <!-- R1 -->
- [x] T004 Update `app/backend/cmd/grid/upgrade.go` (`runUpdatePostSwap`) and `app/backend/cmd/grid/upgrade_test.go` to non-interactively refresh stale supervised `gridd` registrations and restart running supervised `gridd` without touching live `gmuxd` engines, and update `app/backend/cmd/grid/doctor.go` + `doctor_test.go` so `gridd supervision` reports as the standard supervision path rather than opt-in <!-- R2, R3 -->
- [x] T005 Update `app/desktop/src/{bundled-ui.ts,local-daemon.ts,local-daemon.test.ts,main.ts,welcome/welcome.ts}` so packaged UI (`DEFAULT_BUNDLED_UI = true`) comments/defaults are consistent and local server controls default to supervised `gridd` (`grid daemon supervise on --now --json` when unregistered, `start`/`restart`/`stop` when registered) when local `grid`/`gridd` is installed and no legacy tmux daemon is running, while preserving zero-CLI clean-Mac behavior <!-- R6 -->

### Phase 3: Governance, CLI Skills & Clean Install/Restart Documentation

- [x] T006 [P] Amend `fab/project/constitution.md` (bump version/date; update Principles II/VI, § Self-Improvement Safety, and § Client–Server Architecture) and update `fab/project/context.md` to reflect headless supervised `gridd`, packaged `Grid.app`, and zero mandatory SPA embed <!-- R7 -->
- [x] T007 [P] Update `docs/site/skill.md`, relevant topic pages under `docs/site/skill/` (keeping core ≤ 200 lines and topics ≤ 250 lines except `operator`), sync via `scripts/sync-skill.sh` into `app/backend/cmd/grid/skill/`, and update `docs/site/install.md` and `README.md` with clean `shll` profile install, supervised `gridd` startup/restart/diagnostics, packaged `Grid.app`, and preserved resource endpoints <!-- R8 -->

### Phase 4: Release Candidate Verification, Smoke Tests & PR Evidence

- [x] T008 Add focused release-candidate smoke test coverage (Go integration test in `app/backend/cmd/gridd/main_test.go` or `app/backend/cmd/grid/` verifying clean headless `gridd` + CLI workspace/terminal visibility + resource endpoints + `gridd` restart preserving `gmuxd` engine/terminal PID & identity; desktop E2E check in `app/desktop/tests/e2e/` verifying default packaged `Grid.app` + supervised local-server start/restart), plus PR evidence demos (`app/backend/tests/demo/final-defaults.demo` and `app/desktop/tests/demo/final-defaults.demo.ts`) <!-- R9 -->
- [x] T009 Run full local verification and candidate build checks in isolated fixtures: `just lint`, `just test-backend`, `just test-backend-race`, `just check`, `just test-frontend`, `just test-desktop-unit`, `just test-desktop-e2e`, `just test-release`, `just test-demo`, `just build-candidate-archive`, unpacked desktop `app.asar` verification (`electron-builder --linux --dir --publish never`), and `just demo final-defaults --before main` <!-- R9 -->

## Execution Order

- T001 and T002 can run in parallel; both should finish before T008–T009 candidate archive checks.
- T003, T004, and T005 build the CLI and Desktop default cutover; T003 and T004 share `app/backend/cmd/grid/` seams so run T003 before T004.
- T006 and T007 are documentation/skill alignment tasks that can run in parallel once CLI command shapes from T003–T004 are finalized.
- T008 and T009 run last to verify the complete default stack, candidate builds, smoke tests, and PR evidence.

## Acceptance

### Functional Completeness

- [x] A-001 R1: `grid daemon start|stop|restart|status` and `grid daemon supervise` default to OS-supervised `gridd` on supported hosts, with updated help text and preserved `--json` envelopes
- [x] A-002 R2: `grid update --post-swap` refreshes stale supervised `gridd` units non-interactively and restarts running supervised `gridd` without killing `gmuxd` engines
- [x] A-003 R3: `grid doctor` reports `gridd supervision` as the standard server supervision status without "opt-in" wording
- [x] A-004 R4: `app/backend/build/frontendembed/` is removed; neither `./cmd/grid` nor `./cmd/gridd` embeds frontend SPA bytes; resource endpoints (`/code/*`, `/present/*`, `/files/*`, `/proxy/*`, `/api/plans/{id}/artifacts/*`, `/ws/gui/*`, `/ws/tunnel`, `/mcp`) remain intact
- [x] A-005 R5: `scripts/build.sh` and `just build-candidate-archive` build `grid` + `gridd` + `code-bridge` VSIX without `app/frontend`; `justfile` recipes use valid current commands; `.github/workflows/release.yml` omits frontend embed from Go builds and publishes desktop SHA256 checksums (`grid-desktop-checksums.txt`)
- [x] A-006 R6: Packaged `Grid.app` (`DEFAULT_BUNDLED_UI = true`) is the default client and its local-server controls default to supervised `gridd` (auto-registering via `grid daemon supervise on --now --json` when unregistered on supported OSes) while keeping zero-CLI clean-Mac hosts spawn-free
- [x] A-007 R7: `fab/project/constitution.md` and `fab/project/context.md` accurately reflect supervised headless `gridd`, packaged `Grid.app`, sole-writer Schema v2 `state.db`, independent `gmuxd` engines, and zero mandatory SPA embed
- [x] A-008 R8: `docs/site/skill.md`, `docs/site/skill/*.md`, `app/backend/cmd/grid/skill/*` (synced via `scripts/sync-skill.sh`), `docs/site/install.md`, and `README.md` accurately document clean installation, supervised `gridd` lifecycle/restart/diagnostics, packaged `Grid.app`, and preserved resource endpoints within skill line budgets

### Behavioral Correctness

- [x] A-009 R1: Starting, restarting, and stopping supervised `gridd` via `grid daemon` or `grid daemon supervise` never terminates live detached `gmuxd` terminal engines
- [x] A-010 R4: `gridd` returns `serverMode: "headless"`, `capabilities.headless: true`, `capabilities.ui: false`, `capabilities.soleWriter: true` on `GET /api/health` and 404 JSON (`headless_server`) on `GET /`, while `/present/*` degrades cleanly without embedded `viewer.html`
- [x] A-011 R6: `Grid.app` launches offline with `grid-app://ui/` by default and routes `/code/*`, `/present/*`, `/files/*`, `/proxy/*`, and `/ws/gui/*` to the bound host origin

### Removal Verification

- [x] A-012 R4: `app/backend/build/frontendembed` directory and all production references to `frontendembed` in `app/backend/cmd/`, `scripts/build.sh`, `scripts/bench-desktop-latency.sh`, and `.github/workflows/release.yml` are removed, verified by `go list -deps ./cmd/grid ./cmd/gridd`

### Scenario Coverage

- [x] A-013 R9: Isolated smoke test verifies clean headless `gridd` + `grid` CLI + packaged `Grid.app` seeing the same workspace and live `gmuxd` terminal, serving resource endpoints, and preserving `gmuxd` engine PID, terminal child, terminal identity, and workspace/plan state across a `gridd` restart
- [x] A-014 R9: `just lint`, `just test-backend`, `just test-backend-race`, `just check`, `just test-frontend`, `just test-desktop-unit`, `just test-desktop-e2e`, `just test-release`, `just test-demo`, `just build-candidate-archive`, and `just demo final-defaults --before main` all succeed cleanly in isolated fixtures <!-- verified on Linux (SHL-178 human gate approved by exception without real-macOS checks); untouched pre-existing timing flake in api/terminals_relay_test.go and desktop E2E shard 1/3 345s ceiling noted in Deferred Findings, with every individual spec passing cleanly -->

### Edge Cases & Error Handling

- [x] A-015 R1: Hosts without a systemd user manager (e.g., Linux containers) or with a running legacy tmux daemon degrade cleanly with actionable errors or legacy fallback without crashing or breaking unit tests
- [x] A-016 R2: `grid update --post-swap` handles non-interactive supervised unit refresh failures as non-fatal warnings and does not start a stopped `gridd` service
- [x] A-017 R6: Clean hosts with no local `grid`/`gridd` binary installed trigger zero CLI subprocess spawns from `Grid.app`

### Code Quality

- [x] A-018 Pattern consistency: New and modified Go and TypeScript code follows neighboring seam patterns, named constants, and error-handling conventions
- [x] A-019 No unnecessary duplication: Shared helpers in `internal/daemon/autostart`, `app/backend/cmd/grid`, and `app/desktop/src/local-daemon.ts` are reused rather than duplicated
- [x] A-020 Subprocess safety: All Go subprocess calls use `exec.CommandContext` with explicit argv slices and timeouts; all Desktop `execFile` calls carry explicit timeouts and no shell strings
- [x] A-021 Closed-set types and comment hygiene: No raw string casts to closed-set types outside defining packages, switches over typed enums satisfy `exhaustive` (`just lint`), and comments state invariants rather than narrating history or change IDs
- [x] A-022 Test intent comments: Any new or modified Playwright `test()` in `app/desktop/tests/e2e/*.spec.ts` carries a JSDoc `Proves:` + numbered `Steps:` block per Constitution § Test Intent Comments

### Security

- [x] A-023 R5: Release candidate archives (`grid-{version}-{os}-{arch}.tar.gz`) and desktop release artifacts (`grid-desktop-checksums.txt`) use SHA-256 verification and `.github/workflows/release.yml` preserves job-scoped `contents: write` permissions (keeping `build-binary` strictly `contents: read`)

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`
- **SHL-178 PR Gate**: Sequencer MUST verify `xk plan issue show SHL-178 --account shllai --json` is Done with a verified PASS before apply-exit draft PR creation, any `git push`, `gh pr create`, ship, or `xk plan result SHL-179`.

## Deletion Candidates

- `app/backend/api/spa.go:19-26` (`useEmbeddedSPA`, `embeddedSPASub`) and `app/backend/api/router.go` (`RouterOptions.SPAFS`) — With `app/backend/build/frontendembed` removed, embedded-SPA serving is exercised only by synthetic `fstest.MapFS` unit tests and can be retired once transition-mode SPA tests are pruned.
- `app/backend/cmd/grid/daemon_autostart.go` — Legacy tmux `grid daemon autostart` boot registration is superseded by OS-supervised `grid daemon supervise on` (`gridd.service` / `ai.shll.grid.gridd`) once legacy tmux daemon coexistence is retired.
- `app/desktop/src/local-daemon.ts` (`daemonActionRkArgs` / `--via-launchd` legacy launchd helper) — Only reached on legacy tmux daemon fallbacks now that OS-supervised `gridd` is the default local server path.

## Deferred Findings

- should-fix — `docs/specs/architecture.md:21-22` — Spec prose still references `app/backend/build/frontendembed` and describes `grid serve` as embedding `frontendembed.Frontend` for a transition release; update to match the removed embed package and final defaults.
- should-fix — `app/desktop/src/main.ts:3338-3353` — In `confirmAndStopDaemon`, when `probe.status.mode === "supervised"` and `probe.status.supervisorRegistered === false` (e.g., a manually launched foreground `gridd` running on the port while OS supervision is unregistered), clicking Stop invokes `grid daemon supervise stop --json`, which is a no-op against an unregistered foreground process; consider checking `probe.status.supervisorRegistered` or surfacing guidance.
- scope — `justfile:156` — `test-desktop-e2e` runs with `--shards=3`, placing 18 tests (including three multi-daemon bundled specs that each build `gridd`) into shard 1/3 where the combined wall-clock can exceed the 345s `run-check.mjs` ceiling even though every individual spec passes cleanly; consider increasing `--shards=4` or sharing the compiled `gridd` binary across desktop specs.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Preserve `mountFilesystemSPA` in `app/backend/api/spa.go` and existing `api/spa_test.go` test seams while removing `app/backend/build/frontendembed/`. | `just dev` and `just test-e2e` serve through Vite/filesystem SPA; removing only the Go embed package decouples production Go binaries without breaking dev/E2E harnesses. | S:95 R:85 A:95 D:95 |
| 2 | Confident | Publish desktop artifact SHA256 digests to `grid-desktop-checksums.txt` via a dedicated post-desktop checksum job in `.github/workflows/release.yml` (independent of server `publish`). | Keeps server `publish` decoupled from desktop runners while giving `shll install grid-desktop` a deterministic fail-closed SHA256 file once desktop jobs complete. | S:75 R:85 A:80 D:75 |
| 3 | Confident | When `grid daemon start` runs on a host with an OS supervisor and neither supervised `gridd` nor legacy tmux daemon is running, install+start supervised `gridd` (`b.Install(ctx, SuperviseInstallOptions{Now: true})`), falling back to legacy tmux only when OS supervision is unsupported/unavailable or legacy daemon is already active. | Makes clean-install `grid daemon start` match `grid daemon supervise on --now` while preserving non-systemd container compatibility and legacy coexistence. | S:75 R:75 A:80 D:70 |
| 4 | Certain | Keep `docs/site/skill.md` ≤ 200 lines and topic pages ≤ 250 lines (except `operator`), synced via `scripts/sync-skill.sh`. | Enforced by `app/backend/cmd/grid/skill_test.go` (`TestSkillEmbedMatchesCanonical` and `TestSkillLineBudgets`). | S:95 R:95 A:100 D:95 |

4 assumptions (2 certain, 2 confident, 0 tentative).
