# Intake: Build and Negotiate a Headless Grid Server (`gridd`)

**Change**: 261230-glez-headless-gridd-server-negotiation
**Created**: 2026-12-30

## Origin

Initiated from Linear Plan **Grid Client–Server Architecture** (`70174c527c42`), Issue **SHL-170 — A · Build and negotiate a headless Grid server** (`https://linear.app/shllai/issue/SHL-170/a-build-and-negotiate-a-headless-grid-server`), in one-shot `/fab-new` invocation with the plan brief and direct upstream results (`SHL-154` PR #6, `SHL-163` PR #7).

> Plan Goal: Run one locally packaged Grid.app against multiple headless hosts. The CLI must see the same workspaces. Verify that upgrading or rolling back gridd preserves live agents, terminal identity and plan state on Linux and macOS.
>
> Issue Brief (SHL-170): Extract shared startup into foreground `gridd`, retain `grid serve` during transition and extend health with API versions, host identity and capabilities. Teach the isolated runners to select different client and server versions. Produce candidate archives with both executables, checksums and code-bridge assets. Verify fresh startup and refusal of incompatible writes. Document the opt-in migration in the constitution.
>
> Implementation notes: Start in `app/backend/cmd/grid/serve.go`, `api/health.go`, `scripts/build.sh` and `.github/workflows/release.yml`. Keep the old browser entry point for a proposed transition release. Provide a candidate archive fixture for the installer team and document how to run both entry points in isolation. Keep the state directory and stable IDs intact.

## Why

1. **Decoupling headless server hosts from embedded browser UI**: Today, Grid ships a single monolithic `grid` binary whose `grid serve` subcommand always compiles in and serves the embedded browser SPA (`app/backend/build/embed.go` `build.Frontend`), tying server releases and client UI updates together. To run one locally packaged `Grid.app` (and the `grid` CLI) against multiple remote headless Linux/macOS hosts — and to upgrade or roll back a host's server independently of clients — the server runtime must be extracted into a dedicated foreground headless executable (`gridd`).
2. **Safe mixed-version operation and fail-closed write refusal**: Once `Grid.app`, `grid` CLI, and `gridd` can be at different versions across multiple hosts, clients and servers need an explicit negotiation contract on `GET /api/health` (API version range, durable host identity, and server capabilities) plus server-side and store-side refusal of incompatible mutating writes so an out-of-range client or a rolled-back binary never silently corrupts `state.db`, workspaces, or terminal/plan state.
3. **Transition safety and downstream unblocking**: Retaining `grid serve` on the exact same extracted startup engine for a proposed transition release — sharing `$XDG_STATE_HOME/grid/` (`state.db`, `mux/`, `agent-state/`) and preserving all stable IDs — avoids a flag-day cutover. Simultaneously updating the isolated test/demo runners to pair arbitrary client and server versions/binaries and producing dual-binary candidate archives (`grid` + `gridd` + `code-bridge` assets + `checksums.txt`) gives the installer team (`shll`) and downstream client–server plan issues concrete fixtures and verification harnesses immediately.

## What Changes

### 1. Extract Shared Startup & Introduce Foreground `gridd` (Retain Transition `grid serve`)

- **Shared server-boot package** (e.g., `app/backend/internal/serverboot/` or `app/backend/internal/gridd/`):
  - Extract the foreground server lifecycle currently in `app/backend/cmd/grid/serve.go` (`runServe`, `setupSlog`, `warnReservedPorts`, `repointLauncher`, `setupTailscale`, `watchTailscaleSettings`, `startGHHooksWatcher`, `wireMCP`, signal handling, graceful shutdown ordering) into a reusable internal package parameterized by a `RunOptions` struct:
    - `Version string`, `TelemetryRelease bool`, `Headless bool`
    - `SPAFS fs.FS` (nil in headless `gridd`, populated in `grid serve` transition builds)
    - `MCPCommandFactory func() *cobra.Command` / `MCPRunner mcp.Runner` / `SkillBundle []byte` (or shared CLI command builder so `/mcp` works identically under both `gridd` and `grid serve` without duplicating Cobra wiring)
    - Hook seams for `GigFacts`, `PlanTick`/`PlanRouter`, `CronSessionRespawner`, `AutorestoreOnBoot`, `HostOperatorLoop`, and `TmuxVersionProbe` so existing unit tests (`serve_test.go`, `serve_launcher_test.go`, `serve_tailscale_test.go`, `serve_warn_test.go`, `serve_ghhooks_test.go`, `serve_autorestore_test.go`) continue to pass with minimal churn.
- **Separate embedded assets so `gridd` is genuinely headless**:
  - Split `app/backend/build/embed.go` (or move `Frontend` into `app/backend/build/frontendembed` while keeping `CodeBridge` and `TmuxConfig` in `app/backend/build` or sibling subpackages) so compiling `./cmd/gridd` does **not** embed `app/frontend/dist/` bytes into the `gridd` binary.
  - Update `api/spa.go` and `api/router.go` so `api.Server` supports an explicit headless mode (`ServerOptions.Headless` / `SetHeadless(true)` + optional `SPAFS`):
    - When `Headless == true` (`gridd`): do **not** mount the SPA catch-all or `/manifest.json` / `/generated-icons/*` browser-UI routes (or return `404 Not Found` with JSON `{"error":"headless server: browser UI is not served by gridd","code":"headless_server"}` on non-API/WS routes). All API routes (`/api/*`), WebSocket relays (`/ws/state`, `/ws/grid/terminals`, `/ws/terminals`, `/ws/gui/{id}`, `/ws/tunnel`), `/mcp`, `/code*`, `/proxy/*`, and `/present/*` stay fully active.
    - When `Headless == false` (`grid serve`): retain full browser SPA serving (embedded or filesystem `app/frontend/dist`) and PWA identity assets unchanged for the proposed transition release.
- **New foreground binary `app/backend/cmd/gridd`**:
  - Minimal Cobra/flag foreground entrypoint (`gridd [--version|-v] [--help|-h]`), using `-X main.version=... -X main.telemetryRelease=...` ldflags matching `cmd/grid`.
  - Reads the exact same configuration precedence (`code default 6133 < ~/.config/grid/config.yaml port: < GRID_PORT`, `GRID_HOST` default `127.0.0.1`, `GRID_CODE_SERVER_PORT`, `LOG_LEVEL`, `GRID_DAEMON_LOG`) and the exact same state directory (`$XDG_STATE_HOME/grid/` via `internal/apphome`).
  - Runs strictly in the foreground (no `-d`/`--stop`/`--restart` flags; OS service managers or `grid daemon` own background supervision).
  - Resolves code-bridge VSIX assets from either the sibling archive directory (`<exe-dir>/code-bridge/grid-code-bridge.vsix` + `VERSION`, or `<exe-dir>/../share/grid/code-bridge/`) with fallback to `codebridge.Embedded()` so candidate archives carrying external `code-bridge/` assets work seamlessly for both `gridd` and `grid` (while preserving `grid code-server install` compatibility).
- **Retain `grid serve` during transition**:
  - `app/backend/cmd/grid/serve.go` becomes a thin caller of the shared server-boot package with `Headless: false` and the embedded frontend FS.
  - Bare `grid` (no args) continues to delegate to `grid serve` for transition backwards compatibility; `grid serve --help` notes that `gridd` is the headless foreground server entrypoint and `grid serve` is retained for the transition release.

### 2. Durable Host Identity, Extended `GET /api/health`, and Refusal of Incompatible Writes

- **Durable stable Host Identity (`host_id`) in `internal/gridstore`**:
  - Add `PrefixHost = "host_"` to `app/backend/internal/gridstore/id.go` (26-char Crockford Base32 ULID, matching `ws_`, `tab_`, `stk_`, `sfc_`, `res_`).
  - Persist `host_id` in `state.db`'s existing `meta` table (`key = 'host_id'`, `INSERT OR IGNORE` on `bootstrapSchema` / `EnsureHostID()`), never overwriting an existing `host_id` and preserving all existing `ws_*`, `tab_*`, `stk_*`, `sfc_*`, `res_*` IDs and `mux_id`s intact.
  - Expose `HostID() (string, error)` on `gridstore.Store` and `gridstore.Service`. Both `gridd` and `grid serve` reading the same `$XDG_STATE_HOME/grid/grid/state.db` report the identical stable `host_id` across restarts, upgrades, rollbacks, and entrypoint switches.
- **Extended `GET /api/health` (`app/backend/api/health.go`)**:
  - Preserve **every existing field** verbatim (`status`, `hostname`, `tunnel`, `os`, `product`, `gmux`, `tmux`, plus optional `sshHost`, `sshUser`, `instanceName`, `instanceColor`, `canonicalUrl`, `version`) so existing `Grid.app`, browser, and `grid hosts` callers do not break.
  - Add three structured, additive negotiation blocks:
    1. **API version range (`api`)**:
       ```json
       "api": {
         "current": 1,
         "min": 1,
         "max": 1,
         "header": "X-Grid-Api-Version"
       }
       ```
       Backed by exported Go constants (`api.APIVersionCurrent = 1`, `api.APIVersionMin = 1`, `api.APIVersionMax = 1`, `api.HeaderAPIVersion = "X-Grid-Api-Version"`).
    2. **Host identity (`host`)**:
       ```json
       "host": {
         "id": "host_01J...",
         "hostname": "devbox",
         "os": "linux",
         "arch": "amd64",
         "instanceName": "my-box",
         "instanceColor": "blue-2",
         "canonicalUrl": "https://grid-devbox.tail1234.ts.net"
       }
       ```
       (`instanceName`, `instanceColor`, `canonicalUrl` omitted when empty; `id` is the stable durable `host_id` from `state.db`). Also include `serverMode` (`"headless"` for `gridd`, `"transition"` for `grid serve`) — a typed Go enum (`ServerMode` with `ParseServerMode` per `code-quality.md`).
    3. **Capabilities (`capabilities`)**:
       ```json
       "capabilities": {
         "headless": true,
         "ui": false,
         "gridStore": true,
         "gmux": true,
         "tmux": false,
         "mcp": true,
         "tunnel": true,
         "codeBridge": true,
         "apiNegotiation": true
       }
       ```
       Derived from live runtime/wiring state (never hardcoded lies: `gmux`/`tmux` mirror the existing bounded probes, `mcp` reflects `s.mcpHandler != nil`, `tunnel` reflects `s.listenPort > 0`, `codeBridge` reflects whether VSIX asset is resolved, `headless`/`ui` reflect `ServerMode`).
  - Update `internal/hosts/probe.go` (`HealthInfo`) and `app/frontend/src/api/client.ts` (`HealthResponse`) with optional typed fields for `api`, `host`, `capabilities`, and `serverMode`.
- **Refusal of incompatible writes (wire negotiation + store schema guard)**:
  - **Wire middleware (`api/version_guard.go`)**:
    - Update CORS `AllowedHeaders` in `api/router.go` to include `X-Grid-Api-Version` (keeping `AllowedMethods: [GET, POST, OPTIONS]` per Constitution IX).
    - On mutating requests (`POST` under `/api/*`): inspect `X-Grid-Api-Version` header if present:
      - Absent header: allowed (preserves transition compatibility for unversioned callers and legacy scripts).
      - Malformed header (non-integer or `<= 0`): refuse with `400 Bad Request` and `{"error":"invalid X-Grid-Api-Version header ...","code":"invalid_api_version","api":{"current":1,"min":1,"max":1}}`.
      - Out-of-range integer (`v < min || v > max`): refuse **before reaching any handler or touching durable state** with `426 Upgrade Required` and:
        ```json
        {
          "error": "incompatible client API version 2 (server supports 1..1)",
          "code": "incompatible_api_version",
          "clientApiVersion": 2,
          "api": { "current": 1, "min": 1, "max": 1, "header": "X-Grid-Api-Version" }
        }
        ```
    - `GET /api/health` is **never** blocked by `X-Grid-Api-Version` so clients can always probe and negotiate.
    - Expose a shared negotiation helper (`api.CheckAPIVersionCompatibility(clientMin, clientMax int, server HealthAPIVersion) error` or `internal/apiver` package) used by CLI/daemon clients (`cmd/grid`) when talking to a Grid server so clients send `X-Grid-Api-Version: 1` and surface a clear refusal when a target server's advertised range is incompatible.
  - **Store schema version guard (`internal/gridstore`)**:
    - When opening `state.db`, read `meta['schema_version']`. If the recorded integer `schema_version` exceeds `gridstore.SchemaVersion1` (e.g., after rolling back from a future schema v2 binary to a v1 binary), refuse writes fail-closed with a typed `IncompatibleSchemaError` (mapped by `api/grid_store.go` to HTTP `409 Conflict` or `426 Upgrade Required` with `code: "incompatible_schema_version"`) rather than silently overwriting or downgrading the database.
    - Keep `state.db` readable for diagnostics and untouched on refusal.

### 3. Isolated Runners: Independent Client & Server Version / Entrypoint Selection

Teach the repository's isolated throwaway runners to select different client and server versions and entrypoints without touching live workspaces, live `grid serve`/`gridd`, or user `gmuxd`/tmux servers:

- **`scripts/test-e2e.sh`** (used by `just test-e2e`, `just test-desktop-e2e`, `just demo` web/shell lanes):
  - Support independent server selection:
    - `GRID_E2E_SERVER_MODE=gridd|serve` (default `serve` for existing web E2E specs that open Vite/SPA, with `gridd` launching foreground headless `gridd` on `E2E_PORT+1`).
    - `GRID_E2E_SERVER_BIN=<path>` — run a prebuilt server binary (e.g., an extracted candidate archive's `gridd` or `grid`, or an older release binary) instead of compiling the working tree's Go backend.
    - `GRID_E2E_SERVER_REF=<git-ref>` — build the server binary from a detached temporary git worktree at `<git-ref>` (cleaned up on `EXIT`) while keeping the current tree's client/tests.
  - Support independent client selection:
    - `GRID_E2E_CLIENT_REF=<git-ref>` or `GRID_E2E_CLIENT_ROOT=<dir>` — serve frontend/desktop client code from a different git ref or directory (distinct from the server ref/bin), complementing existing `DEMO_SHELL_APP_DIR` and `GRID_E2E_APP_ROOT`.
    - `GRID_E2E_CLI_BIN=<path>` — expose an independently selected `grid` CLI binary to specs/harnesses.
  - Keep existing `GRID_E2E_APP_ROOT` behavior intact so `just demo --before` continues working identically when no split selector is passed.
- **`scripts/demo.sh` (CLI demo rig)**:
  - Build **both** `grid` and `gridd` into `$rig/bin/` (when `cmd/gridd` exists in the target checkout, so `--before <older-ref>` that predates `cmd/gridd` still builds `grid` cleanly without breaking!).
  - Support optional `GRID_DEMO_SERVER_BIN` / `GRID_DEMO_CLIENT_BIN` (or `--server-ref <ref>` / `--client-ref <ref>`) env/flag overrides so isolated CLI demos can directly test mixed client/server combinations and both `gridd` and `grid serve` entrypoints.
- **Add isolated test coverage** (e.g., `scripts/test-isolated-runners.sh` or tests in `scripts/test-demo.sh` + Go integration tests) proving:
  - Mixed-version selector plumbing (`GRID_E2E_SERVER_BIN` / `GRID_E2E_SERVER_REF` / `GRID_E2E_SERVER_MODE=gridd` vs `serve`) resolves cleanly in isolation and cleans up temp worktrees/state/sockets on exit.
  - Fresh startup of `gridd` and `grid serve` against the same isolated `XDG_STATE_HOME` preserves `host.id` and workspace/tab IDs.
  - Incompatible write refusal (`X-Grid-Api-Version: 99` and future `schema_version`) fails closed with zero state mutation.

### 4. Candidate Archives, Checksums, Code-Bridge Assets & Installer Fixture

- **Archive layout contract** (`grid-{version}-{os}-{arch}.tar.gz`):
  ```
  grid
  gridd
  code-bridge/grid-code-bridge.vsix
  code-bridge/VERSION
  ```
  Paired with `checksums.txt` (standard `sha256sum` format over `grid-*.tar.gz`, matching `shll` installer expectations).
- **Shared archive staging script** (`scripts/package-archive.sh`, invoked by both `scripts/build.sh` and `.github/workflows/release.yml`):
  - Packages `grid`, `gridd`, and `code-bridge/{grid-code-bridge.vsix,VERSION}` into `dist/grid-{version}-{os}-{arch}.tar.gz` (using `pigz` when present, falling back to `tar -czf`), verifies all 4 archive entries exist and both executables have `+x`, and writes/updates `dist/checksums.txt` (using `sha256sum` on Linux / `shasum -a 256` on macOS).
- **`scripts/build.sh`**:
  - Builds both `dist/grid` (`./cmd/grid`, with embedded frontend + code-bridge + tmux.conf) and `dist/gridd` (`./cmd/gridd`, headless — no embedded frontend).
  - Supports `--archive` (or a dedicated `just build-candidate-archive` → `scripts/build-candidate-archive.sh` thin recipe) to produce a self-contained **candidate archive fixture** (`dist/candidate/grid-{version}-{os}-{arch}.tar.gz`, `dist/candidate/checksums.txt`, and a small `MANIFEST.json` or README note for the installer team) with verifiable checksums and code-bridge assets.
- **`.github/workflows/release.yml`**:
  - `build-binary` matrix compiles both `./cmd/grid` and `./cmd/gridd` (`CGO_ENABLED=0`, `-ldflags "-s -w -X main.version=${version} -X main.telemetryRelease=true"`) for all four legs (`darwin/arm64`, `darwin/amd64`, `linux/arm64`, `linux/amd64`).
  - Stages `grid`, `gridd`, and `code-bridge/{grid-code-bridge.vsix,VERSION}` (from the `embed-assets` artifact downloaded by `prepare`) into `dist/grid-${version}-${os}-${arch}.tar.gz` via the shared packaging contract, and asserts archive contents before uploading.
  - `publish` generates `checksums.txt` over `grid-*.tar.gz` and uploads both tarballs and `checksums.txt` unchanged.
- **Release test suite** (`scripts/test-release.sh` / `scripts/test-release-suite.sh`):
  - Add a fixture check verifying candidate archive packaging (`grid`, `gridd`, `code-bridge/grid-code-bridge.vsix`, `code-bridge/VERSION`) and `checksums.txt` SHA-256 verification.

### 5. Constitution Amendment & Isolation / Migration Documentation

- **Amend `fab/project/constitution.md`** (Governance `3.6.0` → `3.7.0`, `Last Amended: 2026-12-30`):
  - Add a concise **Client–Server Transition & Opt-In Migration** constraint documenting:
    1. `gridd` is the foreground headless server entrypoint; `grid serve` (browser SPA entrypoint) is retained for one proposed transition release as an opt-in migration path.
    2. Both entrypoints MUST share `$XDG_STATE_HOME/grid/` (`state.db`, `mux/`, `agent-state/`) and keep stable IDs (`host_*`, `ws_*`, `tab_*`, `stk_*`, `sfc_*`, `res_*`, `mux_id`) intact across entrypoint switches, upgrades, and rollbacks.
    3. Clients and servers negotiate compatibility via `GET /api/health` (`api`, `host`, `capabilities`), and servers MUST refuse incompatible writes fail-closed without mutating durable state.
    4. Live `gmuxd` terminals, agents, and plan state MUST survive `gridd` upgrades and rollbacks (reinforcing Principles II and VI).
- **Document isolated execution of both entrypoints and installer handoff**:
  - Update `docs/specs/architecture.md` (or add a dedicated section in `docs/specs/architecture.md` and hydrate memory) with copy-pasteable commands showing how to run both `gridd` and `grid serve` in full isolation (`XDG_STATE_HOME`, `GRID_CONFIG_DIR`, `GRID_HOST`, `GRID_PORT`, `GRID_SERVER_ALLOWLIST`), how to invoke the mixed-version isolated runners (`GRID_E2E_SERVER_MODE`, `GRID_E2E_SERVER_BIN`, `GRID_E2E_SERVER_REF`, `GRID_E2E_CLIENT_REF`), and the candidate archive layout + checksum contract for the installer team.
- **PR Evidence (`just demo`)**:
  - Add a CLI demo (`app/backend/tests/demo/gridd-negotiation.demo`) exercising isolated `gridd` and `grid serve` startup, `/api/health` negotiation payload inspection (API version, stable `host.id` preserved across both entrypoints, `capabilities`), compatible workspace write, and refusal of incompatible write (`X-Grid-Api-Version: 99` → HTTP `426` with zero mutation) to generate verifiable CLI evidence.

## Affected Memory

- `hexokit/daemon-lifecycle`: (modify) Document extracted foreground `gridd` startup, retained transition `grid serve`, shared state home, and isolation guidance.
- `hexokit/api-and-sockets`: (modify) Document extended `GET /api/health` (`api`, `host`, `capabilities`, `serverMode`), `X-Grid-Api-Version` CORS header and mutating-route negotiation middleware (`426 Upgrade Required` / `400`), and headless non-API 404 behavior.
- `hexokit/build-and-release`: (modify) Document dual-binary builds (`grid` + `gridd`), split frontend vs code-bridge embed packages, candidate archive layout (`grid`, `gridd`, `code-bridge/*`, `checksums.txt`), `scripts/build.sh`, and `.github/workflows/release.yml` changes.
- `hexokit/grid-store`: (modify) Document durable `host_id` (`host_<ULID>` in `state.db` `meta`) and fail-closed `schema_version` write-refusal guard on rollback/newer schemas.
- `hexokit/code-bridge`: (modify) Document archive-sibling `code-bridge/` VSIX lookup fallback alongside embedded VSIX for headless `gridd` and installer archives.
- `hexokit/architecture/cli`: (modify) Document `cmd/gridd` foreground binary, transition `grid serve` notice, and CLI API version negotiation header/refusal.
- `hexokit/architecture/testing`: (modify) Document mixed client/server version and entrypoint selection knobs (`GRID_E2E_SERVER_MODE`, `GRID_E2E_SERVER_BIN`, `GRID_E2E_SERVER_REF`, `GRID_E2E_CLIENT_REF`, `GRID_E2E_CLI_BIN`, CLI demo dual-binary rig) and candidate archive fixture verification.

## Impact

- **Go backend**:
  - `app/backend/build/` (split frontend embed from code-bridge / tmux.conf so `gridd` carries zero SPA bytes)
  - `app/backend/internal/serverboot/` (or `internal/gridd/` — extracted shared startup from `cmd/grid/serve.go`)
  - `app/backend/cmd/gridd/` (new headless foreground server binary)
  - `app/backend/cmd/grid/serve.go` + `root.go` + daemon/CLI wiring (thin wrapper over shared startup; transition help text; CLI version header on HTTP writes)
  - `app/backend/api/health.go`, `api/router.go`, `api/spa.go`, `api/version_guard.go`, `api/grid_store.go` (+ unit/integration tests)
  - `app/backend/internal/gridstore/id.go`, `sqlite.go`, `store.go`, `service.go` (durable `host_id`, fail-closed future `schema_version` guard)
  - `app/backend/internal/codebridge/embedded.go` (sibling archive asset lookup + embedded fallback)
  - `app/backend/internal/hosts/probe.go` (additive `HealthInfo` fields)
- **Frontend / Desktop types**:
  - `app/frontend/src/api/client.ts` (additive optional fields on `HealthResponse` for `api`, `host`, `capabilities`, `serverMode`)
- **Build, CI & Isolated Runners**:
  - `scripts/build.sh`, `scripts/package-archive.sh` (or `scripts/build-candidate-archive.sh`), `justfile`
  - `.github/workflows/release.yml`
  - `scripts/test-e2e.sh`, `scripts/demo.sh`, `scripts/test-release.sh` / `scripts/test-release-suite.sh`, `scripts/test-demo.sh`
  - `app/backend/tests/demo/gridd-negotiation.demo` (PR CLI evidence)
- **Governance & Docs**:
  - `fab/project/constitution.md` (v3.7.0 opt-in client–server migration constraint)
  - `docs/specs/architecture.md` (isolated execution guide & candidate archive contract for installer team)
  - 7 memory files listed in Affected Memory
- **Out of Scope (downstream plan issues)**:
  - Modifying `Grid.app` (`app/desktop`) to connect to multiple remote hosts or bundle its own local SPA renderer (handled by later issues in Plan `70174c527c42`).
  - Modifying the external `shll` installer repository itself (we deliver the verified candidate archive fixture and layout contract for the installer team; no untracked cross-repo PRs per Completion & Handoff Rule).
  - Removing `grid serve` or migrating `grid daemon` / Host Operator off `grid-daemon` tmux (deferred until after the proposed transition release).

## Open Questions

- None blocking; the exact HTTP status (`426 Upgrade Required`), header name (`X-Grid-Api-Version`), and additive `/api/health` sub-objects (`api`, `host`, `capabilities`) are captured as explicit Confident/Tentative assumptions below and can be refined via `/fab-clarify` if downstream installer or desktop teams want different field spellings.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Retain `grid serve` alongside new foreground `gridd`, sharing `$XDG_STATE_HOME/grid/` and all stable IDs (`ws_*`, `tab_*`, `stk_*`, `sfc_*`, `res_*`) | Explicitly required by SHL-170 brief and Constitution Principles II & VI | S:95 R:85 A:95 D:95 |
| 2 | Certain | Split embedded `build.Frontend` out of `gridd`'s import graph so `gridd` is genuinely headless (no SPA bytes embedded, no HTML catch-all served) | Directly implied by "headless Grid server" and `app/backend/build/embed.go` inspection; keeps `gridd` binary slim and cleanly separates UI from server | S:85 R:85 A:90 D:90 |
| 3 | Confident | Use additive nested objects `api: {current, min, max, header}`, `host: {id, hostname, os, arch, ...}`, `capabilities: {...}`, and typed `serverMode` (`headless` or `transition`) on `GET /api/health` while preserving all existing top-level fields | Matches existing `/api/health` style (`gmux`, `tmux` nested objects + top-level scalars for backwards compatibility) and Constitution IV (no new route) | S:75 R:80 A:80 D:70 |
| 4 | Confident | Persist stable `host_id` (`host_<ULID>`) in `state.db`'s existing `meta` table via `INSERT OR IGNORE` on schema bootstrap | Reuses the sole Constitution II SQLite store and `gridstore/id.go` prefixed-ULID convention so `gridd` and `grid serve` always share one durable host identity without adding a new file | S:75 R:75 A:85 D:80 |
| 5 | Confident | Enforce wire write-compatibility via optional `X-Grid-Api-Version` header on `POST /api/*` returning HTTP `426 Upgrade Required` (`code: "incompatible_api_version"`) when out of `[min, max]` (and `400` on malformed), allowing absent header during transition, plus fail-closed `gridstore` `schema_version` guard when `db_schema > supported` | Standard HTTP semantics for protocol upgrade refusal; absent-header carve-out prevents breaking existing unversioned transition clients while strictly refusing incompatible versioned clients and rollback schema mismatches | S:70 R:75 A:80 D:70 |
| 6 | Certain | Package candidate and release archives (`grid-{version}-{os}-{arch}.tar.gz`) with root `grid`, `gridd`, and `code-bridge/{grid-code-bridge.vsix,VERSION}` plus `checksums.txt` | Matches SHL-170 brief ("both executables, checksums and code-bridge assets") and preserves existing `grid-{version}-{os}-{arch}.tar.gz` + `checksums.txt` naming for `shll` | S:80 R:80 A:85 D:75 |
| 7 | Certain | Expose isolated runner version/entrypoint selectors via explicit env vars (`GRID_E2E_SERVER_MODE`, `GRID_E2E_SERVER_BIN`, `GRID_E2E_SERVER_REF`, `GRID_E2E_CLIENT_REF`, `GRID_E2E_CLIENT_ROOT`, `GRID_E2E_CLI_BIN`, plus dual-binary CLI demo rig) | Follows existing `GRID_E2E_APP_ROOT` / `DEMO_SHELL_APP_DIR` harness convention in `scripts/test-e2e.sh` and `scripts/demo.sh` with zero impact on existing default runs | S:75 R:85 A:85 D:75 |
| 8 | Confident | Keep `/mcp` in-process Cobra dispatch working in `gridd` by extracting the re-entrant CLI command tree builder or sharing it via an internal package (excluding `Frontend` embed) | Preserves full headless API + MCP parity on `gridd` without shelling out per tool call or duplicating command definitions | S:70 R:75 A:80 D:70 |
| 9 | Confident | Return JSON `404 Not Found` (`code: "headless_server"`) for non-API/WS routes on `gridd` (rather than `405` or plain text `404`) | Clean machine-readable signal for clients/browsers hitting a headless `gridd` origin directly; easily reversible one-line handler choice | S:50 R:90 A:75 D:55 |

9 assumptions (4 certain, 5 confident, 0 tentative, 0 unresolved).
