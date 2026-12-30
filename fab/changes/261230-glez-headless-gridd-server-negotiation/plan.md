# Plan: Build and Negotiate a Headless Grid Server (`gridd`)

**Change**: 261230-glez-headless-gridd-server-negotiation
**Intake**: `intake.md`

## Requirements

### Server Runtime & Entrypoints

#### R1: Extract shared server startup and decouple embedded frontend assets
The Go backend MUST extract the shared foreground server startup sequence currently in `app/backend/cmd/grid/serve.go` into a reusable internal package (`app/backend/internal/serverboot`), and MUST split the embedded frontend SPA filesystem out of the shared `app/backend/build` package (into `app/backend/build/frontendembed`) so headless server builds do not embed `app/frontend/dist/` bytes.

- **GIVEN** a Go binary compiled from `./cmd/gridd`
- **WHEN** `app/backend/cmd/gridd` imports `app/backend/internal/serverboot` and `app/backend/api`
- **THEN** `app/backend/build/frontendembed` is NOT in `./cmd/gridd`'s dependency graph (verified via `go list -deps ./cmd/gridd`)
- **AND** `app/backend/cmd/grid/serve.go` invokes the same `serverboot.Run` startup lifecycle with `Headless: false` and the embedded frontend FS

#### R2: Foreground headless `gridd` binary and transition `grid serve` retention
The repository MUST ship a foreground headless server binary at `app/backend/cmd/gridd` alongside the existing `app/backend/cmd/grid` binary, retaining `grid serve` (and bare `grid` no-args fallback) as the browser SPA entrypoint during the proposed transition release. Both entrypoints MUST read the exact same configuration precedence (`default 6133 < ~/.config/grid/config.yaml port: < GRID_PORT`, `GRID_HOST`, `GRID_CODE_SERVER_PORT`) and the exact same state home (`$XDG_STATE_HOME/grid/` via `internal/apphome`).

- **GIVEN** a fresh isolated `XDG_STATE_HOME` and `GRID_CONFIG_DIR`
- **WHEN** `gridd` starts in the foreground on an isolated loopback port
- **THEN** `gridd` serves `/api/*`, `/ws/state`, `/ws/grid/terminals`, `/ws/terminals`, `/ws/gui/{id}`, `/ws/tunnel`, `/code*`, `/proxy/*`, and `/present/*`
- **AND** `GET /` (and any unknown non-API/WS browser path) returns HTTP `404 Not Found` with JSON `{"error":"headless server: browser UI is not served by gridd","code":"headless_server"}` rather than HTML SPA fallback
- **AND** `gridd --version` prints `gridd version <v>` (matching ldflags `-X main.version=...`)
- **AND** `grid serve` continues serving the embedded/filesystem browser SPA and PWA identity assets unchanged, with `--help` noting `gridd` as the headless foreground server entrypoint

#### R3: Shared durable host identity and intact state/IDs across entrypoints
`app/backend/internal/gridstore` MUST persist a durable, stable host identifier (`host_<26-char Crockford Base32 ULID>`, prefix `PrefixHost = "host_"`) in `state.db`'s existing `meta` table (`key = 'host_id'`) using `INSERT OR IGNORE` on schema bootstrap, and MUST keep all existing state directory paths and stable IDs (`ws_*`, `tab_*`, `stk_*`, `sfc_*`, `res_*`, `mux_id`) intact.

- **GIVEN** a fresh `state.db` opened by `gridd`
- **WHEN** a workspace and tab are created via `POST /api/grid/workspaces`, `gridd` stops, and `grid serve` (or a new `gridd` process) starts against the same `XDG_STATE_HOME`
- **THEN** `GET /api/health` reports the identical `host.id` (`host_*`) across restarts and entrypoint switches
- **AND** `GET /api/grid/host` returns the identical workspace ID (`ws_*`), slug, `mux_id`, tab ID (`tab_*`), and revision

### Health Negotiation & Write Compatibility

#### R4: Extend `GET /api/health` with API versions, host identity, and capabilities
`app/backend/api/health.go` MUST preserve all existing `GET /api/health` fields verbatim (`status`, `hostname`, `tunnel`, `os`, `product`, `gmux`, `tmux`, plus optional `sshHost`, `sshUser`, `instanceName`, `instanceColor`, `canonicalUrl`, `version`) and MUST additively include:
1. `serverMode`: closed-set typed enum `api.ServerMode` (`"headless"` for `gridd`, `"transition"` for `grid serve`, with `ParseServerMode`),
2. `api`: `{"current": 1, "min": 1, "max": 1, "header": "X-Grid-Api-Version"}`,
3. `host`: `{"id": "<host_ULID>", "hostname": "...", "os": "<GOOS>", "arch": "<GOARCH>", "instanceName"?, "instanceColor"?, "canonicalUrl"?}`,
4. `capabilities`: `{"headless": bool, "ui": bool, "gridStore": bool, "gmux": bool, "tmux": bool, "mcp": bool, "tunnel": bool, "codeBridge": bool, "apiNegotiation": true}` derived from live runtime state and wiring.

- **GIVEN** a running `gridd` or `grid serve` server
- **WHEN** a client requests `GET /api/health`
- **THEN** the response is HTTP `200 OK` JSON containing all legacy fields plus `serverMode`, `api`, `host`, and `capabilities`
- **AND** `gridd` reports `serverMode: "headless"`, `capabilities.headless: true`, `capabilities.ui: false` while `grid serve` reports `serverMode: "transition"`, `capabilities.headless: false`, `capabilities.ui: true`
- **AND** `internal/hosts/probe.go` (`HealthInfo`) and `app/frontend/src/api/client.ts` (`HealthResponse`) declare typed optional fields for these additive blocks

#### R5: Refuse incompatible writes fail-closed (wire API version + store schema guard)
The HTTP router (`app/backend/api/router.go`, `app/backend/api/version_guard.go`) MUST add `X-Grid-Api-Version` to CORS `AllowedHeaders` (preserving `AllowedMethods: [GET, POST, OPTIONS]` per Constitution IX) and enforce version compatibility on mutating `POST /api/*` requests:
- Absent `X-Grid-Api-Version` header MUST be allowed for transition compatibility.
- Malformed `X-Grid-Api-Version` (non-integer or `<= 0`) MUST be rejected with HTTP `400 Bad Request` and `code: "invalid_api_version"` before reaching any handler.
- Out-of-range `X-Grid-Api-Version` (`< APIVersionMin` or `> APIVersionMax`) MUST be rejected with HTTP `426 Upgrade Required` and JSON `{"error": "...", "code": "incompatible_api_version", "clientApiVersion": <N>, "api": {"current": 1, "min": 1, "max": 1, "header": "X-Grid-Api-Version"}}` before mutating any durable state.
- `GET /api/health` MUST remain accessible regardless of `X-Grid-Api-Version`.
- `app/backend/internal/gridstore` MUST check `meta['schema_version']` on open and refuse writes fail-closed with a typed `*gridstore.IncompatibleSchemaError` (mapped by `api/grid_store.go` to HTTP `426 Upgrade Required` with `code: "incompatible_schema_version"`) when the stored schema version exceeds `gridstore.SchemaVersion1`, leaving `state.db` unmodified.
- A shared compatibility helper (`api.CheckAPIVersionCompatibility`) and CLI HTTP write callers (`app/backend/cmd/grid/plan_clear_daemon.go`, etc.) MUST send `X-Grid-Api-Version: 1` and surface clear refusal errors on HTTP `426`.

- **GIVEN** a running `gridd` server supporting API version `1..1`
- **WHEN** a client sends `POST /api/grid/workspaces` with header `X-Grid-Api-Version: 99`
- **THEN** the server responds with HTTP `426 Upgrade Required`, `code == "incompatible_api_version"`, and `api == {current:1, min:1, max:1, header:"X-Grid-Api-Version"}`
- **AND** `state.db` workspace count and host revision are unchanged
- **AND** when `state.db` `meta['schema_version']` is `'2'`, `POST /api/grid/workspaces` is refused with HTTP `426 Upgrade Required` and `code == "incompatible_schema_version"` without mutating `state.db`

### Isolated Runners & Mixed-Version Verification

#### R6: Teach isolated runners to select independent client and server versions/entrypoints
The isolated test and demo runners (`scripts/test-e2e.sh` and `scripts/demo.sh`) MUST support selecting independent server and client versions, binaries, and entrypoints on the throwaway per-worktree rig without touching live workspaces, live daemons, or user `gmuxd`/tmux servers:
- `scripts/test-e2e.sh` MUST support:
  - `GRID_E2E_SERVER_MODE=serve|gridd` (default `serve`),
  - `GRID_E2E_SERVER_BIN=<path>` (run a prebuilt `gridd` or `grid` executable),
  - `GRID_E2E_SERVER_REF=<git-ref>` (build the server binary from a detached temporary worktree at `<git-ref>`, reaped on `EXIT`),
  - `GRID_E2E_CLIENT_ROOT=<dir>` and `GRID_E2E_CLIENT_REF=<git-ref>` (serve frontend/desktop client code from an independent checkout/ref, reaped on `EXIT`),
  - `GRID_E2E_CLI_BIN=<path>` (expose an explicit `grid` CLI binary to Playwright/rig processes).
- `scripts/demo.sh` CLI lane MUST build both `grid` and `gridd` (when `cmd/gridd` exists in the target checkout, preserving `--before` compatibility with older refs) into `$rig/bin/`, and MUST support `GRID_DEMO_SERVER_BIN` / `GRID_DEMO_CLIENT_BIN` (and `--server-ref <ref>` / `--client-ref <ref>`) overrides.

- **GIVEN** an isolated run with `GRID_E2E_SERVER_MODE=gridd` or `GRID_E2E_SERVER_BIN=/path/to/gridd` paired with a different `GRID_E2E_CLIENT_REF` or working-tree client
- **WHEN** `scripts/test-e2e.sh` or `scripts/demo.sh` executes
- **THEN** the runner launches the selected server binary/mode on the derived throwaway port triple with isolated `XDG_STATE_HOME` / `GRID_CONFIG_DIR` / tmux socket family
- **AND** every temporary worktree, server process group, tmux server, and `gmuxd` daemon is cleaned up on exit

### Packaging, Candidate Archives & Code-Bridge Assets

#### R7: Candidate and release archives with both executables, checksums, and code-bridge assets
`scripts/package-archive.sh` (shared by `scripts/build.sh` and `.github/workflows/release.yml`), `scripts/build.sh`, `justfile`, and `.github/workflows/release.yml` MUST compile both `grid` (`./cmd/grid`) and `gridd` (`./cmd/gridd`) and package `grid-{version}-{os}-{arch}.tar.gz` containing:
- `grid` (executable)
- `gridd` (executable)
- `code-bridge/grid-code-bridge.vsix`
- `code-bridge/VERSION`
paired with `checksums.txt` (`sha256sum` format). `app/backend/internal/codebridge/embedded.go` MUST resolve sibling archive `code-bridge/{grid-code-bridge.vsix,VERSION}` next to the running executable (or `<exe-dir>/../share/grid/code-bridge/`) before falling back to embedded `build.CodeBridge`. A candidate archive fixture builder (`scripts/build.sh --archive` / `just build-candidate-archive`) and verification tests (`scripts/test-release.sh` / `scripts/test-release-suite.sh`) MUST validate archive entries and SHA-256 checksums.

- **GIVEN** a production build via `scripts/build.sh --archive` (or `.github/workflows/release.yml` `build-binary` + `publish`)
- **WHEN** `dist/grid-{version}-{os}-{arch}.tar.gz` and `dist/checksums.txt` are produced
- **THEN** `sha256sum -c checksums.txt` succeeds
- **AND** `tar -tzf` lists `grid`, `gridd`, `code-bridge/grid-code-bridge.vsix`, and `code-bridge/VERSION`
- **AND** extracting the archive to an isolated directory lets `gridd` start headless and report `capabilities.codeBridge: true`

### Governance, Documentation & PR Evidence

#### R8: Document opt-in client–server migration in Constitution and isolation guide in specs
`fab/project/constitution.md` MUST be amended (Governance `3.6.0` → `3.7.0`, `Last Amended: 2026-12-30`) to record the opt-in client–server migration contract (`gridd` foreground headless entrypoint, transition retention of `grid serve`, shared `$XDG_STATE_HOME/grid/` and intact stable IDs, mandatory `/api/health` negotiation and fail-closed write refusal, live terminal/plan survival across upgrades and rollbacks). `docs/specs/architecture.md` MUST document how to run both `gridd` and `grid serve` in isolation, how to use the mixed-version runner selectors, and the candidate archive layout + checksum contract for the installer team.

- **GIVEN** `fab/project/constitution.md` and `docs/specs/architecture.md`
- **WHEN** a developer or installer engineer reads them
- **THEN** the opt-in migration policy, exact isolated launch commands for both `gridd` and `grid serve`, mixed-version runner variables, and candidate archive layout/checksum contract are documented unambiguously

#### R9: Fresh startup & incompatible-write verification (tests + CLI PR evidence)
Automated Go tests, release/demo shell tests, and a CLI demo (`app/backend/tests/demo/gridd-negotiation.demo`) MUST verify:
1. Fresh startup of `gridd` and `grid serve` against isolated temp state,
2. Identical `host.id` and preserved workspace/tab IDs when switching between `gridd` and `grid serve`,
3. Headless `gridd` refusing browser SPA routes with JSON `404`,
4. Refusal of incompatible writes (`X-Grid-Api-Version: 99` → HTTP `426` with zero mutation; future `schema_version` → HTTP `426` with zero mutation),
5. Candidate archive contents and SHA-256 verification.

- **GIVEN** `just test-backend`, `just test-release`, `just test-demo`, and `just demo gridd-negotiation`
- **WHEN** executed on the isolated throwaway rigs
- **THEN** all checks pass without touching live workspaces, live daemons, or user `gmuxd`/tmux servers

### Non-Goals

- Modifying `app/desktop` (`Grid.app`) multi-host UI or local SPA bundling — owned by downstream issues in Plan `70174c527c42`.
- Modifying the external `shll` installer repository — this PR supplies the verified candidate archive fixture and layout contract for the installer team.
- Removing `grid serve` or migrating `grid daemon` / Host Operator off `grid-daemon` tmux — retained during the proposed transition release.
- Moving all 150 CLI files out of `app/backend/cmd/grid/` — `cmd/grid` retains its existing layout while sharing `internal/serverboot` with `cmd/gridd`.

### Design Decisions

#### Split `build/frontendembed` from `build` so `gridd` has zero embedded SPA bytes
**Decision**: Move `//go:embed all:frontend` into `app/backend/build/frontendembed`, keeping `CodeBridge` and `TmuxConfig` in `app/backend/build`, and pass `SPAFS fs.FS` optionally into `api.Server` (via `ServerOptions` / `SetSPAFS`) rather than importing `build.Frontend` inside `api/spa.go`.
**Why**: Go's `//go:embed` binds every package imported into a binary; keeping `Frontend` in `grid/build` would bloat `gridd` with the entire SPA + 19.6 MB viewer assets even if SPA routes were disabled. Splitting the embed subpackage lets `go list -deps ./cmd/gridd` prove zero SPA embedding structurally.
**Rejected**: Build tags (`//go:build headless`) — complicates `go test ./...`, IDE analysis, and CI compilation compared to an explicit package boundary.
*Introduced by*: 261230-glez-headless-gridd-server-negotiation

#### Hook-parameterized `internal/serverboot` over relocating 150 `cmd/grid` files
**Decision**: Extract the shared daemon startup sequence from `cmd/grid/serve.go` (plus `reserved.go`, `serve_autorestore.go`, and `gig_facts_daemon.go` helpers) into `app/backend/internal/serverboot`, exposing optional `Hooks` (`WireMCP`, `BuildHostOperatorLoop`, `CronSessionRespawner`, `OnServerReady`) so `cmd/grid/serve.go` injects its full CLI/Cobra wiring while `cmd/gridd` boots cleanly with zero dependency on `cmd/grid`. `GET /api/health` truthfully reports `capabilities.mcp` from `s.mcpHandler != nil`.
**Why**: Avoids a 150-file move across `cmd/grid/` that would churn git history, test packages, and memory paths, while giving `gridd` and `grid serve` one single startup implementation for config, logging, port warnings, `stdioexec`, tmux pipes, `gigfacts`, `api.Server`, `tmuxctl.Supervisor`, Tailscale, snapshotter, cron ticker, watchers, and graceful shutdown.
**Rejected**: Relocating all of `cmd/grid` into `internal/gridcli` (massive diff unrelated to SHL-170's headless server scope); duplicating `serve.go` in `cmd/gridd` (immediate drift hazard).
*Introduced by*: 261230-glez-headless-gridd-server-negotiation

#### Optional `X-Grid-Api-Version` header with HTTP `426 Upgrade Required` + `gridstore` schema guard
**Decision**: Enforce wire compatibility via an optional `X-Grid-Api-Version` integer header on `POST /api/*` routes (absent header allowed for transition clients; malformed → `400`; out-of-range → `426 Upgrade Required` with `code: "incompatible_api_version"` and the server's `api` range), paired with a fail-closed `meta['schema_version'] > SchemaVersion1` guard in `internal/gridstore` returning `*IncompatibleSchemaError` (HTTP `426`, `code: "incompatible_schema_version"`).
**Why**: HTTP `426 Upgrade Required` unambiguously separates protocol/version mismatch from validation (`400`) and CAS conflicts (`409`); allowing absent headers preserves zero-breakage transition for existing clients while enforcing strict refusal on versioned clients and preventing silent DB corruption on rollback.
**Rejected**: Requiring `X-Grid-Api-Version` unconditionally on day one (would break existing `Grid.app` and scripts during the transition release); rejecting `GET /api/health` (clients need `/api/health` to discover the server's supported range).
*Introduced by*: 261230-glez-headless-gridd-server-negotiation

## Tasks

### Phase 1: Setup

- [x] T001 Split embedded frontend assets into `app/backend/build/frontendembed/embed.go` (moving `Frontend` out of `app/backend/build/embed.go`, updating `app/backend/build/frontendembed/frontend/.gitkeep` or embed path while keeping `scripts/build.sh` and `.github/workflows/release.yml` aligned) and update `app/backend/api/spa.go` to accept an optional `SPAFS fs.FS` + `ServerMode` (`headless` vs `transition`) on `api.Server` <!-- R1 -->
- [x] T002 [P] Update `app/backend/internal/codebridge/embedded.go` and `app/backend/internal/codebridge/version_test.go` to resolve `code-bridge/grid-code-bridge.vsix` and `code-bridge/VERSION` from archive-sibling directories (`<exe-dir>/code-bridge`, `<exe-dir>/../share/grid/code-bridge`) with fallback to embedded `build.CodeBridge` <!-- R7 --> <!-- rework: HasAssets() embedded fs.Stat fallback should reject size == 0 to match Embedded() -->

### Phase 2: Core Implementation

- [x] T003 Add `PrefixHost = "host_"`, `NewHostID()`, durable `meta['host_id']` bootstrap (`INSERT OR IGNORE`) + `HostID() (string, error)`, and fail-closed future `schema_version` detection (`IncompatibleSchemaError`) in `app/backend/internal/gridstore/id.go`, `app/backend/internal/gridstore/sqlite.go`, `app/backend/internal/gridstore/store.go`, `app/backend/internal/gridstore/service.go`, and unit tests in `app/backend/internal/gridstore/sqlite_test.go` <!-- R3 -->
- [x] T004 Implement `ServerMode` closed-set enum, `APIVersionCurrent`/`Min`/`Max`/`HeaderAPIVersion` constants, `CheckAPIVersionCompatibility`, extended `GET /api/health` (`serverMode`, `api`, `host`, `capabilities`), and `X-Grid-Api-Version` write-refusal middleware + CORS header in `app/backend/api/health.go`, `app/backend/api/version_guard.go`, `app/backend/api/router.go`, `app/backend/api/grid_store.go`, `app/backend/api/spa.go`, plus comprehensive tests in `app/backend/api/health_test.go` and `app/backend/api/version_guard_test.go` <!-- R4 --> <!-- rework: remove zero-call-sites (*Server).SetServerMode in api/spa.go -->
- [x] T005 [P] Update `app/backend/internal/hosts/probe.go` (`HealthInfo`), `app/backend/internal/hosts/probe_test.go`, `app/frontend/src/api/client.ts` (`HealthResponse`), and `app/backend/cmd/grid/plan_clear_daemon.go` (send `X-Grid-Api-Version` header and handle `426` refusal clearly) <!-- R4 -->
- [x] T006 Extract shared server startup (`Run`, `Options`, `Hooks`, `setupSlog`, `warnReservedPorts`, `repointLauncher`, `startGHHooksWatcher`, `setupTailscale`, `watchTailscaleSettings`, `startAutorestoreOnBoot`, `gigFacts` helpers, graceful shutdown) from `app/backend/cmd/grid/serve.go` into `app/backend/internal/serverboot/` with unit tests, and refactor `app/backend/cmd/grid/serve.go` (plus `reserved.go`, `serve_autorestore.go`, `gig_facts_daemon.go`) to delegate to `serverboot.Run` with `Headless: false` and `frontendembed.Frontend` while keeping all existing `cmd/grid/serve*_test.go` tests passing <!-- R1 --> <!-- rework: skip RepointLauncher in headless gridd mode so ~/.local/share/grid/bin/grid is never overwritten to point at gridd, and add regression test in serverboot/boot_test.go -->
- [x] T007 Create foreground headless binary entrypoint `app/backend/cmd/gridd/main.go` (with `--version`/`-v`, `--help`/`-h`, ldflags `version` and `telemetryRelease`, `serverboot.Run` with `Headless: true`) and integration tests in `app/backend/cmd/gridd/main_test.go` verifying fresh startup, zero `frontendembed` dependency, headless `404` on `/`, shared `host.id` and workspace/tab preservation across `gridd` ↔ `grid serve`, and `426` refusal of incompatible writes <!-- R2 --> <!-- rework: align gridd --help text to omit MCP since WireMCP is unwired (capabilities.mcp is false) -->

### Phase 3: Integration & Edge Cases

- [x] T008 Add shared archive packaging script `scripts/package-archive.sh`, update `scripts/build.sh` (build both `dist/grid` and `dist/gridd`, support `--archive` / candidate archive fixture output with `checksums.txt`), add `build-candidate-archive` thin recipe in `justfile`, and update `.github/workflows/release.yml` `build-binary` to compile and archive `grid`, `gridd`, and `code-bridge/{grid-code-bridge.vsix,VERSION}` for all 4 targets <!-- R7 -->
- [x] T009 [P] Teach `scripts/test-e2e.sh` and `scripts/demo.sh` independent client/server selection (`GRID_E2E_SERVER_MODE`, `GRID_E2E_SERVER_BIN`, `GRID_E2E_SERVER_REF`, `GRID_E2E_CLIENT_ROOT`, `GRID_E2E_CLIENT_REF`, `GRID_E2E_CLI_BIN`, dual-binary CLI rig building both `grid` and `gridd` when present, `GRID_DEMO_SERVER_BIN`/`GRID_DEMO_CLIENT_BIN`/`--server-ref`/`--client-ref`) with full temp-worktree and process cleanup on `EXIT` <!-- R6 --> <!-- rework: remove unused GRID_E2E_SMOKE_ONLY branch and quote E2E_BACKEND_BIN / E2E_CLIENT_ROOT in spawn_group -->
- [x] T010 Add candidate archive + checksum verification tests to `scripts/test-release.sh` (or `scripts/test-package-archive.sh` wired into `scripts/test-release-suite.sh`) and extend `scripts/test-demo.sh` to verify dual-binary `grid`+`gridd` CLI rig and mixed server/client selector isolation <!-- R7 -->
- [x] T011 Add CLI PR evidence demo `app/backend/tests/demo/gridd-negotiation.demo` exercising isolated `gridd` and `grid serve` startup, `/api/health` negotiation payload, shared `host.id` & workspace persistence across entrypoints, headless `/` refusal, and `X-Grid-Api-Version: 99` HTTP `426` write refusal <!-- R9 -->

### Phase 4: Polish

- [x] T012 Amend `fab/project/constitution.md` (Governance `3.6.0` → `3.7.0`, `Last Amended: 2026-12-30`) with the opt-in client–server (`gridd`) transition & migration constraint, and update `docs/specs/architecture.md` with isolated run instructions for both `gridd` and `grid serve`, mixed-version runner selectors, and the candidate archive layout + checksum contract for the installer team <!-- R8 -->
- [x] T013 Run full bounded verification (`just lint`, `just test-backend`, `just test-backend-race`, `just check`, `just test-frontend`, `just test-release`, `just test-demo`, `just build`, candidate archive check, and `just demo gridd-negotiation`) and fix any failures <!-- R9 --> <!-- rework: re-verify affected suites after rework fixes -->

## Execution Order

- T001 blocks T004, T006, T007, and T008 (asset embed path and `api.Server` headless/SPAFS seam).
- T003 blocks T004 and T007 (`host_id` and `IncompatibleSchemaError` feed `GET /api/health` and `api/grid_store.go`).
- T004 and T006 block T007 (`cmd/gridd` calls `serverboot.Run` and serves extended `/api/health` + version guard).
- T002 and T007 block T008, T010, and T011 (archive packaging and CLI demo need `cmd/gridd` and sibling `code-bridge/` lookup).
- T005, T009, and T012 can run in parallel once their upstream interfaces (T004/T007) are settled; T013 runs last.

## Acceptance

### Functional Completeness

- [x] A-001 R1: `app/backend/internal/serverboot` owns the extracted shared server startup, `app/backend/cmd/grid/serve.go` delegates to it, and `go list -deps ./cmd/gridd` contains no `frontendembed` package.
- [x] A-002 R2: `app/backend/cmd/gridd` builds and runs in the foreground, honors the same config/state precedence as `grid serve`, returns JSON `404` (`code: "headless_server"`) on non-API/WS routes, and `grid serve` still serves the browser SPA during transition.
- [x] A-003 R3: `gridstore` durably persists `host_<ULID>` in `state.db` `meta['host_id']` and preserves identical `host.id`, `ws_*`, `tab_*`, `stk_*`, `sfc_*`, `res_*`, and `mux_id` values across restarts and `gridd` ↔ `grid serve` switches.
- [x] A-004 R4: `GET /api/health` retains all existing fields and emits `serverMode`, `api` (`current`/`min`/`max`/`header`), `host` (`id`/`hostname`/`os`/`arch`/optional fields), and runtime-derived `capabilities`; `internal/hosts` and `app/frontend/src/api/client.ts` types match.
- [x] A-005 R5: `POST /api/*` with out-of-range `X-Grid-Api-Version` returns HTTP `426 Upgrade Required` (`code: "incompatible_api_version"`) with zero state mutation; malformed header returns `400` (`code: "invalid_api_version"`); absent header stays allowed; `GET /api/health` is never blocked; future `state.db` `schema_version` refuses writes fail-closed with HTTP `426` (`code: "incompatible_schema_version"`).
- [x] A-006 R6: `scripts/test-e2e.sh` supports `GRID_E2E_SERVER_MODE`, `GRID_E2E_SERVER_BIN`, `GRID_E2E_SERVER_REF`, `GRID_E2E_CLIENT_ROOT`, `GRID_E2E_CLIENT_REF`, and `GRID_E2E_CLI_BIN`, and `scripts/demo.sh` builds both `grid` and `gridd` (when present) and supports server/client ref/binary overrides with complete `EXIT` cleanup.
- [x] A-007 R7: `scripts/build.sh`, `scripts/package-archive.sh`, `just build-candidate-archive`, and `.github/workflows/release.yml` produce `grid-{version}-{os}-{arch}.tar.gz` containing `grid`, `gridd`, `code-bridge/grid-code-bridge.vsix`, and `code-bridge/VERSION` plus verified `checksums.txt`, and `internal/codebridge` resolves sibling archive assets before embedded fallback.
- [x] A-008 R8: `fab/project/constitution.md` (v3.7.0) documents the opt-in client–server migration rules, and `docs/specs/architecture.md` documents isolated `gridd` + `grid serve` execution, mixed-version runners, and the candidate archive contract for the installer team.

### Behavioral Correctness

- [x] A-009 R2: Existing `cmd/grid/serve*_test.go` and `api/health_test.go` / `api/spa_test.go` behaviors pass without regressions for `grid serve` transition mode.
- [x] A-010 R5: CORS `AllowedMethods` remains `[GET, POST, OPTIONS]` (Constitution IX) while `AllowedHeaders` admits `X-Grid-Api-Version`.
- [x] A-011 R7: `.github/workflows/release.yml` keeps all actions 40-char SHA-pinned, job-scoped least-privilege permissions, and explicit `timeout-minutes` intact.

### Scenario Coverage

- [x] A-012 R9: Go integration tests in `app/backend/cmd/gridd/main_test.go` exercise fresh `gridd` startup, workspace creation, restart, `gridd` ↔ `grid serve` state continuity, headless `/` 404, and incompatible write refusal (`426`).
- [x] A-013 R9: `scripts/test-release-suite.sh` verifies candidate archive layout (`grid`, `gridd`, `code-bridge/*`) and SHA-256 `checksums.txt` validation.
- [x] A-014 R9: `scripts/test-demo.sh` and `just demo gridd-negotiation` pass on isolated throwaway rigs and produce verifiable CLI evidence transcripts.

### Edge Cases & Error Handling

- [x] A-015 R5: Incompatible `X-Grid-Api-Version` (`0`, `-1`, `"abc"`, `2`, `99`) and future `state.db` `schema_version` (`2`) leave `state.db` revision and rows byte-for-byte unchanged.
- [x] A-016 R6: `scripts/demo.sh --before <older-ref>` succeeds cleanly even when the older ref has no `app/backend/cmd/gridd` directory.
- [x] A-017 R7: `internal/codebridge.Embedded()` degrades gracefully (`ok=false`, no error) when neither sibling archive assets nor embedded VSIX are present (dev build).

### Code Quality

- [x] A-018 Pattern consistency: New Go enums (`api.ServerMode`) use a named type with constants and a `Parse*` function, and exhaustive switches follow `fab/project/code-review.md` (`just lint` passes cleanly).
- [x] A-019 No unnecessary duplication: Shared server boot (`internal/serverboot`) and archive packaging (`scripts/package-archive.sh`) avoid duplicating logic across `grid`/`gridd` or `build.sh`/`release.yml`.
- [x] A-020 Process execution discipline: All Go subprocess calls use `exec.CommandContext` with bounded timeouts; no shell string construction (`fab/project/code-quality.md`).
- [x] A-021 Thin justfile: Any new `justfile` recipe is a one-liner delegating to `scripts/` (Constitution VIII).
- [x] A-022 Verification green: `just lint`, `just test-backend`, `just test-backend-race`, `just check`, `just test-frontend`, `just test-release`, and `just test-demo` pass within fast-feedback bounds.

### Security

- [x] A-023 R5: `X-Grid-Api-Version` parsing rejects arbitrary strings, negative numbers, and integer overflow without panic or handler execution.
- [x] A-024 R7: Candidate archive staging and `codebridge` sibling-path lookup resolve paths cleanly via `filepath.Join` / `os.Executable` without shell interpolation or path traversal.

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/backend/cmd/grid/serve.go:33-89,157-163` (`resolveManagedInstalled`, `warnReservedPorts`, `repointLauncher`, `startGHHooksWatcher`, `managedPollingEnabled`, `setupTailscale`, `watchTailscaleSettings`) — thin pass-through wrappers kept solely so legacy `cmd/grid/serve*_test.go` tests compile unchanged; removable once those tests migrate to `internal/serverboot`.
- `app/backend/cmd/grid/serve_autorestore.go` (`startAutorestoreOnBoot`) and `app/backend/cmd/grid/gig_facts_daemon.go` (`startGigFacts`) — thin test-compatibility shims delegating directly to `internal/serverboot`.
- `app/backend/api/spa.go:22-27` (`useEmbeddedSPA`, `embeddedSPASub`) — package-global SPA embed test seams made redundant by per-server `RouterOptions.SPAFS`; removable once older `api/spa_test.go` and `api/pwa_test.go` tests pass `RouterOptions.SPAFS`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Move `build.Frontend` to `app/backend/build/frontendembed` and pass `SPAFS fs.FS` into `api.Server` so `cmd/gridd` has zero frontend embed dependency | Cleanest Go package boundary; provable via `go list -deps ./cmd/gridd` without build-tag complexity | S:90 R:85 A:95 D:90 |
| 2 | Confident | Keep `cmd/grid` in place and parameterize `internal/serverboot.Run` with optional hooks (`WireMCP`, `BuildHostOperatorLoop`, `CronSessionRespawner`, `OnServerReady`), with `gridd` reporting `capabilities.mcp` truthfully from `s.mcpHandler != nil` | Avoids moving 150 CLI files while giving `gridd` and `grid serve` one shared startup implementation; `capabilities.mcp` stays strictly accurate | S:75 R:80 A:85 D:75 |
| 3 | Confident | Use `426 Upgrade Required` for both wire `incompatible_api_version` and store `incompatible_schema_version` write refusals (and `400 Bad Request` for malformed `X-Grid-Api-Version`) | Distinct, standard HTTP status separating version/schema incompatibility from client syntax errors (`400`) and CAS revision conflicts (`409`) | S:75 R:85 A:85 D:75 |
| 4 | Confident | Look up archive-sibling `code-bridge/{grid-code-bridge.vsix,VERSION}` at `<exe-dir>/code-bridge` and `<exe-dir>/../share/grid/code-bridge` before falling back to embedded `build.CodeBridge` | Supports both flat extracted tarballs (`grid`, `gridd`, `code-bridge/`) and FHS-style installs (`bin/gridd`, `share/grid/code-bridge/`) with zero breakage for standalone `dist/grid` builds | S:75 R:85 A:85 D:80 |
| 5 | Confident | Default `GRID_E2E_SERVER_MODE` to `serve` in `scripts/test-e2e.sh` so existing browser E2E suites stay green unchanged, while `GRID_E2E_SERVER_MODE=gridd` exercises headless `gridd` against Vite/desktop clients | Preserves full backwards compatibility with all 20 existing web E2E shards and desktop E2E shards | S:80 R:90 A:90 D:85 |

5 assumptions (1 certain, 4 confident, 0 tentative).
