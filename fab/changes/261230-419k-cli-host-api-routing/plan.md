# Plan: Run CLI workspace and terminal operations through the host API

**Change**: 261230-419k-cli-host-api-routing
**Intake**: `intake.md`

## Requirements

### Shared Hosts Registry & Default Host

#### R1: Backward-compatible `default_host` in `~/.config/grid/hosts.yaml` without credentials
`internal/hosts` (`app/backend/internal/hosts/`) and Desktop Shell (`app/desktop/src/hosts-yaml.ts`) SHALL extend `hosts.yaml` schema `version: 1` with an optional top-level `default_host` string field while keeping all existing v1 files without `default_host` readable and valid. Both Go and Desktop implementations MUST honor `GRID_CONFIG_DIR` identically (`<GRID_CONFIG_DIR>/hosts.yaml` over `$HOME/.config/grid/hosts.yaml`), MUST reject embedded URL credentials (`user:pass@host`) and any credential keys (`token`, `password`, `authorization`, `secret`, `api_key`) in `hosts.yaml` on read and write, MUST validate `default_host` with `ValidateName` when non-empty, MUST atomically update `default_host` when `UpdateName` renames the default host, and MUST clear `default_host` when `Remove` removes the default host. A hand-edited dangling `default_host` (syntactically valid name not in `hosts`) SHALL remain loadable so CLI tools can inspect or clear it, while target resolution fails closed before mutation.

- **GIVEN** an existing `hosts.yaml` v1 file with two hosts and no `default_host` key
- **WHEN** `hosts.Load` (Go) and `loadHostsYaml` (Desktop) read the file
- **THEN** both succeed with `DefaultHost == ""` and all existing entries intact
- **GIVEN** a `hosts.yaml` containing `default_host: vm1` and host entry `vm1`
- **WHEN** `UpdateName` renames `vm1` to `vm-prod`
- **THEN** `default_host` atomically updates to `vm-prod` under the sidecar flock
- **GIVEN** a `hosts.yaml` entry with embedded URL credentials or a `token:` field
- **WHEN** Go or Desktop parses or saves the file
- **THEN** validation fails and leaves any existing file on disk untouched

#### R2: Desktop `default_host` preservation, window-switch isolation, and shared fixtures
`app/desktop/src/hosts-yaml.ts` and `app/desktop/src/hosts.ts` MUST preserve `default_host` verbatim across all desktop add, edit, rename (keeping `default_host` aligned when renaming the default entry), removal, and sync operations. Switching the active desktop window (`hosts.json` `activeId`) MUST NOT read, modify, or clear `default_host` in `hosts.yaml`. A shared fixture suite under `configs/fixtures/hosts-yaml/` SHALL be consumed by both Go tests (`app/backend/internal/hosts/`) and Desktop Node tests (`app/desktop/src/hosts-yaml.test.ts`, `app/desktop/src/hosts.test.ts`) covering add, edit, rename, removal, conflicting writes, `default_host` preservation, and credential rejection.

- **GIVEN** `hosts.yaml` has `default_host: vm-a` and hosts `vm-a`, `vm-b`
- **WHEN** Desktop switches its active window from `vm-a` to `vm-b` (`hosts.json` `activeId`) or adds/edits another host
- **THEN** `hosts.yaml` still contains `default_host: vm-a`
- **GIVEN** shared fixtures in `configs/fixtures/hosts-yaml/`
- **WHEN** both Go backend tests and Desktop Node tests execute against those fixtures
- **THEN** both implementations produce identical validation, mutation, conflict-rejection, and serialization outcomes

#### R3: Standalone `grid hosts default` CLI management
`grid hosts` (`app/backend/cmd/grid/hosts.go`) SHALL expose `grid hosts default [<name>] [--clear] [--json]`:
- No arguments inspects and displays the configured default host (name and URL, or local default when unset; flags a dangling `default_host` explicitly).
- `<name>` validates that `<name>` exists in `hosts.yaml` (exit 2 with remedy `grid hosts list` / `grid hosts add <url>` if missing) and persists `default_host: <name>` atomically.
- `--clear` clears `default_host` atomically (idempotent when already unset).
- Passing both `<name>` and `--clear` exits 2 as a usage error.
All `grid hosts` subcommands (`add`, `list`, `default`, `remove`, `check`) MUST work standalone on a machine with only the `grid` binary (no local server, desktop, `gmux`, or `tmux`).

- **GIVEN** a standalone machine with only `grid` and no local server, desktop, `gmux`, or `tmux`
- **WHEN** the user runs `grid hosts add <url> --name vm1`, `grid hosts default vm1`, `grid hosts default`, and `grid hosts default --clear`
- **THEN** each command succeeds, updates `~/.config/grid/hosts.yaml` (or `$GRID_CONFIG_DIR/hosts.yaml`) atomically, and emits valid human and `--json` output

### Host Target Selection, Auth, API Negotiation & Error Mapping

#### R4: Explicit local and authenticated remote host target selection with fail-closed semantics
A dedicated client package `app/backend/internal/gridclient/` SHALL resolve the target host for Grid host operations with strict precedence:
1. Explicit `--host <name|http(s)://url>` (highest precedence, overriding `default_host` and local origin)
2. Configured `default_host` in `hosts.yaml` (when `--host` is absent)
3. Local server origin (`resolveOrigin(ctx)`) when neither `--host` nor `default_host` is configured

Every client call MUST carry selection metadata (`Source`: `flag` | `default` | `local`, host name, origin), apply explicit per-operation deadlines, attach `X-Grid-Api-Version: 1`, and support authenticated remote targets via native Tailscale/`tsnet` HTTPS and optional bearer token from `GRID_API_TOKEN` (`Authorization: Bearer <token>`, never persisted in `hosts.yaml`). Missing host names, dangling `default_host`, unreachable hosts, auth failures (`401`/`403`), or API/schema incompatibility (`426` or disjoint health API version range) MUST fail closed before any mutation with ZERO fallback to local disk/sockets or a running local server, and every error MUST identify the selected host, selection source, and a concrete remedy.

- **GIVEN** two remote hosts (`vm-a` unreachable, `vm-b` reachable) plus a running local server, with `default_host: vm-a`
- **WHEN** the user runs a workspace or terminal command without `--host`
- **THEN** it fails closed naming `vm-a`, its origin, and a remedy (`grid hosts check vm-a` / `grid hosts default --clear`) without touching the running local server
- **WHEN** the user runs the same command with `--host vm-b`
- **THEN** `--host vm-b` overrides `default_host: vm-a` and operates against `vm-b`
- **GIVEN** a remote server enforcing `GRID_API_TOKEN`
- **WHEN** the CLI calls without matching `GRID_API_TOKEN`
- **THEN** the server rejects with HTTP `401` before mutation and the CLI fails closed naming the host and auth remedy

#### R5: API version compatibility negotiation and independent client updates
`gridclient` SHALL negotiate compatibility against `GET /api/health` (`api.CheckAPIVersionCompatibility`) and handle HTTP `426 Upgrade Required` responses (`incompatible_api_version`, `incompatible_schema_version`) fail-closed before mutation. An updated client MUST remain compatible with an older server that either advertises an overlapping `[min, max]` range or omits the `api` field (pre-negotiation v1 server), while failing closed with an explicit version-mismatch diagnostic and upgrade/rollback remedy when version ranges do not overlap.

- **GIVEN** a compatible older server whose `GET /api/health` omits `api` metadata or advertises `{min: 1, max: 1}`
- **WHEN** a newer `gridclient` supporting `[1, 2]` connects and operates a workspace
- **THEN** negotiation selects the compatible version (`1`) and operations succeed
- **GIVEN** a server advertising an incompatible API range (or returning HTTP `426`)
- **WHEN** the CLI attempts a mutation
- **THEN** it fails closed before mutation naming the host, client/server version ranges, and upgrade remedy

#### R6: Optional server-side bearer token authentication middleware (`api/auth.go`)
When `GRID_API_TOKEN` is configured (non-empty) on the server (`gridd` or `grid serve`), `api/router.go` SHALL enforce constant-time `Authorization: Bearer <token>` authentication on `/api/*` requests (excluding `GET /api/health` liveness probes so host discovery and version negotiation remain readable, OR verifying token on all mutating and `/api/grid/*` routes — specifically, enforce on all `/api/*` routes other than `GET /api/health`), rejecting missing or invalid tokens with HTTP `401 Unauthorized` (`{"error":"authentication required","code":"unauthorized"}`) before any handler mutates state. When `GRID_API_TOKEN` is unset, existing unauthenticated local/tsnet behavior is unchanged.

- **GIVEN** a server started with `GRID_API_TOKEN=secret-test-token`
- **WHEN** a remote client calls `POST /api/grid/workspaces` without the matching Bearer header
- **THEN** the server responds HTTP `401` (`code: "unauthorized"`) and `state.db` is untouched
- **WHEN** the client supplies `Authorization: Bearer secret-test-token`
- **THEN** the request succeeds normally

### Shared Server Operations for Terminal Control, Riff & Idempotent Reconciliation

#### R7: Server-side Grid terminal control endpoints with ownership & stale-target rejection
`api/router.go` and `app/backend/api/grid_terminals.go` SHALL expose uniform GET/POST endpoints (Constitution IX) guarded by `apiVersionGuardMiddleware` and backed by shared `gridstore.Service` + `gmux` operations:
- `GET /api/grid/terminals` (filterable by `workspace` or `mux_id`): returns live terminal metadata (`mux_id`, `terminal_id`, `incarnation`, `state`, `title`, `cwd`, `command`, reconciled `agent_state` + `agent_state_duration`) and ownership/viewer facts (`viewers`, `owner_client_id`, `viewer_count`) from `GmuxViewers()`.
- `POST /api/grid/terminals/capture`: resolves Grid targets (`tab_*`, `sfc_*`, `res_*`, `<ws>/<tab_*>`, or `mux_id` + `terminal_id`), enforces optional `expected_incarnation` and live target presence (rejecting stale/closed/mismatched targets with `404`/`409` `code: "stale_target"` or `"not_found"`), captures scrollback via server-side `gmux`, and attaches CWD, reconciled agent state, optional prompt classification, and ownership facts.
- `POST /api/grid/terminals/send`: resolves target, enforces stale-target/incarnation checks and server-side agent-state gate (`active` → `409` `code: "agent_busy"` unless `force`; `waiting` → `409` `code: "agent_waiting"` unless `answer` or `force`), and sends text (+ optional Enter), raw paste, or key tokens via `gmux`.
- `POST /api/grid/terminals/await`: bounded server-side wait loop for target agent state (`until`, `after_active`, `timeout`), returning `{report, target, elapsed_ms}` or failing with `gone`/`stale_target` if the terminal dies or mismatches.
- `POST /api/grid/terminals/kill`: resolves target, enforces stale-target/incarnation checks and agent-state gate (`active`/`waiting` unless `force`), closes the terminal in `gmuxd`, and reconciles workspace state.

- **GIVEN** a Grid workspace tab with a live terminal whose `incarnation` is `2`
- **WHEN** a client requests capture, send, await, or kill with `expected_incarnation: 1` (or against a closed surface/terminal)
- **THEN** the server rejects the request with `code: "stale_target"` (HTTP `409`) or `code: "not_found"` (HTTP `404`) without mutating terminal state
- **GIVEN** a viewer registered in `GmuxViewers()` owning terminal `T`
- **WHEN** `GET /api/grid/terminals` is called
- **THEN** the response reports the terminal's `owner_client_id`, `viewer_count`, and `incarnation` consistently with live server ownership

#### R8: Server-side `POST /api/grid/riff` and `GET /api/grid/ops/{opId}` receipt reconciliation (one-worker guarantee)
`api/router.go` and `app/backend/api/grid_riff.go` SHALL expose:
- `POST /api/grid/riff`: executes `riff.SpawnGrid` through the server's `gridstore.Service` and `MuxManager` with an `op_id` (`op_<ULID>`) guarded by an in-memory singleflight reservation AND durable `state.db` `idempotency` persistence (scope `ws_id` or `host`, payload digest check). A concurrent or retried `POST /api/grid/riff` carrying the same `op_id` and matching payload MUST wait on the in-flight launch or replay the committed receipt (`idempotent_replay: true`) without spawning a second worktree, tab, or terminal. Reusing an `op_id` with a different payload digest MUST fail with HTTP `409` `code: "idempotency_conflict"`.
- `GET /api/grid/ops/{opId}` (optional `?scope=<wsId|host>`): read-only receipt reconciliation returning `{op_id, status: "committed"|"in_flight"|"unknown", result?, error?}`.
- On an ambiguous client HTTP timeout/disconnect during `POST /api/grid/riff` (or idempotent workspace/layout mutations), `gridclient` MUST query `GET /api/grid/ops/{opId}` before retrying: returning the committed receipt if `committed`, waiting/reconciling if `in_flight`, and retrying with the same `op_id` only if `unknown`.
- On an ambiguous client timeout during `POST /api/grid/terminals/send`, `gridclient` and `cmd/grid/mux_grid.go` MUST NEVER retry or replay terminal input; they MUST return an explicit ambiguous-timeout operational error directing the caller to inspect with `capture`/`await`.

- **GIVEN** a `grid riff` launch whose first HTTP response times out after the server starts spawning
- **WHEN** the client reconciles via `GET /api/grid/ops/{opId}` or retries with the same `op_id`
- **THEN** exactly ONE worktree, ONE Grid tab, and ONE worker terminal exist on the server, and the client receives the single consistent receipt
- **GIVEN** a `grid mux send` call whose HTTP request times out ambiguously
- **WHEN** the timeout triggers
- **THEN** the client issues zero retry HTTP requests and returns an operational error warning that terminal input was not replayed

### CLI Routing Through Host API & MCP Isolation

#### R9: Route `grid grid`, `grid mux` (Grid path), and `grid riff` through the Host HTTP API
- `app/backend/cmd/grid/grid.go` SHALL route `grid grid import-tmux` through `POST /api/grid/import-tmux` and add API-backed subcommands under `grid grid` (`host`, `workspace create|list|get|update|delete|order`, `tab create|update|close|order`, `surface add|move|update|close`, `layout`, `closed list|reopen`, `resolve`) routed exclusively through `gridclient` → `/api/grid/*` (removing direct CLI `gridstore.OpenDefaultStore()` and `snapshot.CaptureServer()` calls). Consistent IDs (`host_*`, `ws_*`, `tab_*`, `stk_*`, `sfc_*`, `res_*`, `mux_id`) and workspace undo history (`closed list` + `closed reopen`) MUST work identically for local and remote hosts.
- `app/backend/cmd/grid/mux_grid.go` SHALL route Grid terminal operations (`send`, `capture`, `kill`, `await`, `panes`) through `gridclient` → `/api/grid/terminals/*` (removing direct CLI `gridstore.OpenDefaultStore()` and direct `gmux.Dial` calls), keeping CLI text output, `--json` envelopes, and exit codes stable.
- `app/backend/cmd/grid/riff.go` SHALL route Grid spawns (`runRiffGrid`) through `gridclient` → `POST /api/grid/riff` with `op_<ULID>` and ambiguous-timeout reconciliation via `GET /api/grid/ops/{opId}`, keeping CLI text output, `--json` envelopes, and exit codes (`0`/`1`/`2`/`3`) stable, and allowing remote `--repo <path>` without requiring local cwd to be a git repo when targeting a remote host.

- **GIVEN** a standalone client machine with NO local `grid`/`gridd` server, NO `gmux`, and NO `tmux`, configured with `default_host: vm1` pointing at a headless `gridd`
- **WHEN** the user runs `grid grid workspace create`, `grid grid tab create`, `grid grid layout`, `grid grid tab close`, `grid grid closed list`, `grid grid closed reopen`, `grid grid resolve`, `grid mux panes`, `grid mux capture`, `grid mux send`, and `grid riff`
- **THEN** every command succeeds over the HTTP API with consistent server-minted IDs, preserved undo history, and stable CLI output/exit codes

#### R10: Isolate MCP execution from client dispatch, enforce allowlist, and preserve local-only & explicit MCP boundaries
- `app/backend/cmd/grid/host_dispatch.go`, `app/backend/cmd/grid/mcp_client.go`, `app/backend/cmd/grid/mcp_runner.go`, and `app/backend/cmd/grid/target_resolve.go` SHALL separate:
  1. **Grid Host API operations** (`grid grid *`, Grid `grid mux *`, `grid riff`): resolve target via `--host` > `default_host` > local server over `/api/grid/*`.
  2. **Localhost-only lifecycle, hooks, and recovery operations** (`serve`, `daemon *`, `desktop`, `update`, `upgrade`, `doctor`, `shell-init`, `ports`, `url`, `whoami`, `tailscale`, `code-server`, `openai-mcp`, `telemetry`, `hosts *`, `agent hook`, `agent-hook`, `agent setup`, `agent teardown`, `mux guard`, `tmux-guard`, `mux init-conf`, `mux snapshot *`, `mux reap`, `mux upgrade-tmux`, `context *`, `mcp` stdio): NEVER consult `default_host` and reject `--host` cleanly with exit 2 naming why the verb is local-only.
  3. **Explicit MCP targeting** (`grid mcp tools`, `grid mcp call`): preserve explicit `--host` → `<host>/mcp` and omitted `--host` → local `/mcp` (never redirected by `default_host`).
  4. **MCP tool-child execution** (`startedAsMCPToolChild || mcp.IsToolChild(ctx)`): MUST completely bypass client host dispatch (`default_host` ignored, explicit `--host` and non-self cross-host targets rejected with exit 2 before any host resolution or network dial, zero recursion, zero local fallback on remote targets) and MUST enforce `mcp.Table` allowlist and `neverTools`.

- **GIVEN** `hosts.yaml` has `default_host: vm-remote`
- **WHEN** an MCP tool call runs inside `inProcessMCPRunner` (or with `RK_MCP_TOOL_CHILD=1`)
- **THEN** `default_host` is ignored, `--host` and cross-host targets exit 2, unlisted/`neverTools` commands remain unreachable, and zero recursive HTTP or `/mcp` calls are made
- **WHEN** the user runs `grid daemon status`, `grid agent hook`, `grid mux snapshot list`, or `grid mcp tools` without `--host`
- **THEN** each stays strictly local despite `default_host: vm-remote`

#### R11: CLI evidence transcript (`just demo`)
An isolated CLI demo script at `app/backend/tests/demo/cli-host-api.demo` SHALL exercise standalone host registration, `grid hosts default` set/inspect/clear, `--host` override, unreachable default failure, and workspace/terminal/resolve operations against an isolated server rig without touching any live workspaces, producing verifiable Before/After transcripts via `just demo cli-host-api --before <merge-base>`.

- **GIVEN** the isolated `just demo` CLI rig
- **WHEN** `just demo cli-host-api` runs
- **THEN** it produces a deterministic transcript showing host management, default-host precedence, fail-closed error remedies, and API-routed workspace/terminal commands

### Design Decisions

#### Backward-compatible `default_host` in `hosts.yaml` v1
**Decision**: Store the CLI default host as an optional top-level `default_host` key in `~/.config/grid/hosts.yaml` (`version: 1`) rather than introducing a separate config file or bumping schema version to 2.
**Why**: Satisfies the requirement to reuse `~/.config/grid/hosts.yaml` and `GRID_CONFIG_DIR`, keeps existing entries readable across CLI and Desktop Shell, shares one atomic flock (`hosts.yaml.lock`) so renames/removals keep `default_host` consistent, and lets Desktop Shell keep its per-window `activeId` isolated in `<userData>/hosts.json`.
**Rejected**: Storing CLI default in `config.yaml` (splits host rename/remove consistency across two unlocked files) or bumping `hosts.yaml` to `version: 2` (breaks compatibility with older clients/desktop).
*Introduced by*: 261230-419k-cli-host-api-routing

#### Dedicated `internal/gridclient` over `/api/grid/*` instead of routing Grid operations over `/mcp`
**Decision**: Route Grid workspace, layout, import, resolve, terminal control, and `riff` CLI operations through a dedicated `internal/gridclient` HTTP client targeting `/api/grid/*` rather than extending `/mcp` host dispatch.
**Why**: Headless `gridd` intentionally leaves `/mcp` unwired (`capabilities.mcp: false`), `/api/grid/*` already carries `X-Grid-Api-Version` fail-closed guards, `expected_rev` optimistic concurrency, `op_id` idempotency, and `closed` undo history, and separating client HTTP dispatch from MCP tool execution guarantees airtight isolation with zero recursion.
**Rejected**: Tunneling Grid CLI commands through `/mcp` (fails on headless `gridd`, mixes LLM tool allowlist constraints with CLI operations, and blurs MCP isolation).
*Introduced by*: 261230-419k-cli-host-api-routing

#### Singleflight + `state.db` idempotency + `GET /api/grid/ops/{opId}` for `riff`, never-replay for terminal send
**Decision**: Pair `POST /api/grid/riff` with an in-memory per-`op_id` singleflight map, durable `state.db` `idempotency` persistence, and a read-only `GET /api/grid/ops/{opId}` reconciliation route while explicitly forbidding retry/replay on `POST /api/grid/terminals/send`.
**Why**: Guarantees at most one worktree and worker terminal even when a client times out mid-spawn and retries, while preventing duplicate keystrokes or prompt replays in live agent terminals on ambiguous network failures.
**Rejected**: Blind client HTTP retries (spawns duplicate workers or duplicates terminal input); stateless server spawns without in-flight tracking (race window while `wt create` and `gmuxd` boot).
*Introduced by*: 261230-419k-cli-host-api-routing

## Tasks

### Phase 1: Setup & Shared Host Store

- [x] T001 Extend `app/backend/internal/hosts/{store,validate,probe}.go` with backward-compatible `default_host`, credential rejection (URL userinfo + forbidden YAML keys), atomic `SetDefaultHost`/`ClearDefaultHost`, rename/remove `default_host` sync, and unit tests in `app/backend/internal/hosts/` <!-- R1 -->
- [x] T002 [P] Create shared cross-language fixtures under `configs/fixtures/hosts-yaml/` covering existing v1 files, add, edit, rename (incl. default), removal (incl. default), conflicting writes, and credential rejection <!-- R1 -->
- [x] T003 [P] Update `app/desktop/src/hosts-yaml.ts` and `app/desktop/src/hosts.ts` to parse/preserve/round-trip `default_host`, reject credential fields, keep desktop window switches (`hosts.json` `activeId`) isolated from `default_host`, and consume `configs/fixtures/hosts-yaml/` in `app/desktop/src/hosts-yaml.test.ts` and `app/desktop/src/hosts.test.ts` <!-- R2 -->
- [x] T004 Add `grid hosts default [<name>] [--clear] [--json]` in `app/backend/cmd/grid/hosts.go` and verify standalone host commands work with no local server/desktop/gmux/tmux in `app/backend/cmd/grid/hosts_test.go` <!-- R3 -->

### Phase 2: Server Operations, Auth & Host Client

- [x] T005 Add optional `GRID_API_TOKEN` constant-time bearer auth middleware in `app/backend/api/auth.go`, wire it into `app/backend/api/router.go`, and add unit tests in `app/backend/api/auth_test.go` <!-- R6 -->
- [x] T006 Implement `app/backend/api/grid_terminals.go` (`GET /api/grid/terminals`, `POST /api/grid/terminals/{capture,send,await,kill}`) backed by `gridstore.Service`, `gmux`, and `GmuxViewers()` with ownership reporting, agent-state gates, and stale-target/incarnation rejection, plus tests in `app/backend/api/grid_terminals_test.go` <!-- R7 -->
- [x] T007 Implement `app/backend/api/grid_riff.go` (`POST /api/grid/riff`, `GET /api/grid/ops/{opId}`) and extend `app/backend/internal/gridstore/idempotency.go` with `LookupOp(opID, scope)` plus in-flight singleflight deduplication guaranteeing one worker on concurrent/retried launches, with tests in `app/backend/api/grid_riff_test.go` <!-- R8 -->
- [x] T008 Wire new `/api/grid/terminals/*`, `/api/grid/riff`, and `/api/grid/ops/{opId}` routes into `app/backend/api/router.go` and ensure `GET /api/grid/resolve` (`app/backend/api/grid_store.go`) rejects stale/closed targets and reports terminal ownership/incarnation cleanly <!-- R7 -->
- [x] T009 Implement `app/backend/internal/gridclient/` (`target.go`, `client.go`, `errors.go`, `client_test.go`) with `--host` > `default_host` > local precedence, `GRID_API_TOKEN` bearer auth, `/api/health` API compatibility negotiation (including compatible older servers and HTTP `426` fail-closed), per-operation deadlines, `GET /api/grid/ops/{opId}` ambiguous-timeout reconciliation, explicit never-replay for terminal send, and structured error remedies naming the selected host <!-- R4 -->

### Phase 3: CLI Routing & MCP Isolation

- [x] T010 Refactor `app/backend/cmd/grid/grid.go` to route `grid grid import-tmux` through `POST /api/grid/import-tmux` and add API-backed `grid grid` subcommands (`host`, `workspace`, `tab`, `surface`, `layout`, `closed`, `resolve`) via `gridclient`, updating `app/backend/cmd/grid/grid_test.go` <!-- R9 -->
- [x] T011 Refactor `app/backend/cmd/grid/mux_grid.go` to route Grid terminal control (`send`, `capture`, `kill`, `await`, `panes`) through `gridclient` → `/api/grid/terminals/*` (never replaying terminal input, rejecting stale targets, preserving output and exit codes), with tests in `app/backend/cmd/grid/mux_grid_test.go` <!-- R9 -->
- [x] T012 Refactor `app/backend/cmd/grid/riff.go` (`runRiffGrid`) to route Grid spawns through `gridclient` → `POST /api/grid/riff` with `op_<ULID>` and `GET /api/grid/ops/{opId}` timeout reconciliation, preserving output and exit codes (`0`/`1`/`2`/`3`), updating `app/backend/cmd/grid/riff_grid_test.go` <!-- R9 -->
- [x] T013 Refactor `app/backend/cmd/grid/host_dispatch.go`, `app/backend/cmd/grid/mcp_client.go`, `app/backend/cmd/grid/mcp_runner.go`, `app/backend/cmd/grid/target_resolve.go`, and `app/backend/cmd/grid/root.go` to separate Grid Host API routing from local-only lifecycle/hooks/recovery commands, preserve explicit MCP targeting (`mcp tools`/`mcp call`), and isolate MCP tool-child execution (`default_host` ignored, `--host`/cross-host rejected exit 2, allowlist/`neverTools` enforced, zero recursion or local fallback), updating `app/backend/cmd/grid/host_dispatch_test.go` and `app/backend/cmd/grid/mcp_test.go` <!-- R10 -->

### Phase 4: End-to-End Proofs, Demo & Qualification

- [x] T014 Add comprehensive integration tests in `app/backend/cmd/grid/host_api_integration_test.go` proving: standalone CLI with no local server/desktop/gmux/tmux, two-host + running-local-server precedence & unreachable-default fail-closed, authenticated remote target, independent client vs compatible older server & incompatible `426` server, consistent IDs & undo history (`closed`/`reopen`), terminal ownership & stale-target rejection, retried `riff` launch produces exactly one worker, terminal send never replays on timeout, and MCP isolation/allowlist/no-recursion <!-- R4 -->
- [x] T015 Add CLI evidence demo script `app/backend/tests/demo/cli-host-api.demo` and run bounded verification (`just lint`, `just test-backend`, `just test-backend-race`, desktop unit tests, `just test-demo`, `just demo cli-host-api`) <!-- R11 -->

## Execution Order

- T001 blocks T004 and T009; T002 and T003 can run alongside T001 once the `default_host` field contract is set, with T001 and T003 both validating against T002's shared fixtures.
- T005, T006, T007, T008 establish the server HTTP API before T009 (`gridclient`) and T010–T013 (CLI routing & MCP isolation).
- T014 and T015 run after T001–T013 to prove all end-to-end invariants and collect CLI demo evidence.

## Acceptance

### Functional Completeness

- [x] A-001 R1: `internal/hosts` supports optional top-level `default_host` in `hosts.yaml` v1, keeps existing v1 files readable, honors `GRID_CONFIG_DIR`, rejects credentials (URL userinfo and YAML credential fields), syncs `default_host` on rename, and clears it on remove
- [x] A-002 R2: Desktop `app/desktop/src/hosts-yaml.ts` and `hosts.ts` preserve `default_host` across add/edit/rename/removal/sync, keep window switches isolated from `default_host`, and both Go and Desktop tests pass against shared fixtures in `configs/fixtures/hosts-yaml/`
- [x] A-003 R3: `grid hosts default [<name>] [--clear] [--json]` sets, inspects, and clears the default host and works standalone without local server, desktop, gmux, or tmux
- [x] A-004 R4: `internal/gridclient` resolves `--host` > `default_host` > local, supports authenticated remote targets (`tsnet` / `GRID_API_TOKEN`), enforces per-operation deadlines, fails closed before mutation without local fallback, and names the selected host and a useful remedy on every error
- [x] A-005 R5: `internal/gridclient` negotiates API compatibility against `GET /api/health`, interoperates with a compatible older server (omitted `api` block or overlapping version range), and fails closed on incompatible versions or HTTP `426`
- [x] A-006 R6: Server optional `GRID_API_TOKEN` middleware rejects unauthenticated `/api/*` requests with HTTP `401` before mutation while preserving unconfigured local behavior and `GET /api/health`
- [x] A-007 R7: `GET /api/grid/terminals` and `POST /api/grid/terminals/{capture,send,await,kill}` run through shared server `gridstore.Service` + `gmux` + `GmuxViewers()`, report terminal ownership/incarnation, enforce agent-state gates, and reject stale/closed targets
- [x] A-008 R8: `POST /api/grid/riff` and `GET /api/grid/ops/{opId}` use `op_id` singleflight + durable `state.db` idempotency so retried launches after an ambiguous timeout reconcile the receipt and create at most one worker, while `POST /api/grid/terminals/send` is never replayed
- [x] A-009 R9: `grid grid` (host/workspace/tab/surface/layout/closed/resolve/import-tmux), `grid mux` (Grid send/capture/kill/await/panes), and `grid riff` route exclusively through the Host HTTP API with consistent IDs, undo history, stable output, and stable exit codes
- [x] A-010 R10: MCP execution is isolated from client host dispatch (`default_host` ignored, `--host`/cross-host rejected exit 2, allowlist/`neverTools` enforced, zero recursion or local fallback), local lifecycle/hooks/recovery stay strictly local, and explicit `grid mcp tools`/`grid mcp call` targeting is preserved
- [x] A-011 R11: `app/backend/tests/demo/cli-host-api.demo` runs cleanly on the isolated `just demo` rig without touching live workspaces

### Behavioral Correctness

- [x] A-012 R4: With two remote hosts (`default_host` unreachable, second host reachable) and a running local server, default-host calls fail closed without touching the local server and `--host <second>` overrides the unreachable default
- [x] A-013 R9: Standalone CLI with no local server, desktop, gmux, or tmux registers a remote host, sets/inspects/clears default, creates/updates/lays out/closes/reopens workspace tabs, resolves addresses, and controls terminals end-to-end

### Scenario Coverage

- [x] A-014 R7: Integration tests prove consistent IDs, closed/reopen undo history, live terminal ownership reporting, and stale-target/incarnation rejection
- [x] A-015 R8: Integration tests prove one worker after a retried `riff` launch following an ambiguous timeout and zero replay on timed-out terminal send
- [x] A-016 R10: Integration tests prove MCP allowlist/`neverTools` enforcement, no recursion when `default_host` is set, and local-only refusal for `--host` on lifecycle/hooks/recovery verbs
- [x] A-017 R5: Tests prove independent client updates succeed against a compatible older server fixture and fail closed on an incompatible server

### Edge Cases & Error Handling

- [x] A-018 R1: Conflicting concurrent writes and malformed/credential-bearing `hosts.yaml` files fail without clobbering existing disk state
- [x] A-019 R3: Dangling `default_host` (pointing to a manually removed entry) can be inspected and cleared via `grid hosts default`, while any host operation fails closed before mutation with a clear remedy
- [x] A-020 R9: CLI error mapping preserves exit codes (`0` ok, `1` operational / riff precondition, `2` usage/validation, `3` riff subprocess) and `--json` envelope structure

### Code Quality

- [x] A-021 Pattern consistency: New Go closed-set enums use named types with `Parse*` functions and `//exhaustive:enforce` switches where appropriate; uniform `GET`/`POST` routes match Constitution IX
- [x] A-022 No unnecessary duplication: Shared `gridstore.Service`, `internal/hosts`, `internal/riff`, and `api.CheckAPIVersionCompatibility` are reused rather than duplicated
- [x] A-023 Process & subprocess safety: Every subprocess call uses `exec.CommandContext` with explicit argument slices and bounded timeouts (Constitution I)
- [x] A-024 Verification: `just lint`, `just test-backend`, `just test-backend-race`, desktop unit tests, `just test-demo`, and `just demo cli-host-api` pass within Fast Feedback deadlines

### Security

- [x] A-025 R1: No credentials or tokens are ever accepted or persisted in `hosts.yaml` entries or URLs; bearer tokens are compared in constant time (`crypto/subtle`) and never printed in errors or transcripts
- [x] A-026 R10: MCP tool-child boundary cannot pivot to remote hosts via `--host`, cross-host URLs, or `default_host`

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/backend/cmd/grid/riff.go:396-540` (`specLaunchesAgent`, `checkRiffAgentPreset`, and the unreachable tmux-only branch after `if isGridMode { return runRiffGrid(...) }`) — agent-preset validation moved server-side to `api/grid_riff.go`, leaving `specLaunchesAgent` and `checkRiffAgentPreset` referenced only by dead code
- `app/backend/api/version_guard.go:25-30` (`api.HealthAPIVersion`) — identical to `hosts.HealthAPIVersion` after `CheckAPIVersionCompatibility` moved to `internal/hosts`; can become a type alias `type HealthAPIVersion = hosts.HealthAPIVersion`

## Deferred Findings

- should-fix — `app/backend/api/grid_riff.go:153-427` — `handleGridRiff` (~280 lines) and `app/backend/api/grid_terminals.go:129-297` (`handleGridTerminalsList`, ~168 lines) are long orchestration handlers; extracting validation/singleflight helpers would better match `fab/project/code-quality.md`
- should-fix — `docs/memory/hexokit/grid-store.md` — Missing cross-reference in `intake.md` Affected Memory: hydrate should also document `PrefixOp`, `NewOpID`, `OpLookupStatus`/`ParseOpLookupStatus`, `Store.LookupOp`, `Store.RecordOp`, and `Service.AgentStateDir` in `docs/memory/hexokit/grid-store.md`

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Extend `hosts.yaml` v1 with optional top-level `default_host` rather than bumping to v2 or creating a second file | Preserves backward compatibility with existing entries, keeps atomic flock consistency across renames/removals, and isolates desktop `hosts.json` `activeId` | S:85 R:80 A:90 D:85 |
| 2 | Certain | Expose default host CLI management as `grid hosts default [<name>] [--clear] [--json]` | Matches set/inspect/clear requirement and existing `grid` `--clear` flag convention | S:80 R:85 A:85 D:75 |
| 3 | Confident | Add `grid grid` subcommands (`host`, `workspace`, `tab`, `surface`, `layout`, `closed`, `resolve`) alongside `import-tmux` | Provides full standalone CLI workspace/layout/undo/resolve operation over `/api/grid/*` with zero local server/gmux/tmux dependency | S:75 R:75 A:80 D:65 |
| 4 | Confident | Support optional `GRID_API_TOKEN` bearer auth on `/api/*` (exempting `GET /api/health` liveness) alongside native `tsnet` `WhoIs` | Enables authenticated direct HTTP(S) remote VMs without storing credentials in `hosts.yaml` while keeping health/version probing functional | S:65 R:75 A:75 D:60 |
| 5 | Certain | Use `op_<ULID>` singleflight + `state.db` idempotency + `GET /api/grid/ops/{opId}` for `POST /api/grid/riff` and never retry `POST /api/grid/terminals/send` | Guarantees one worker after retried launch and zero terminal input replay on ambiguous timeout | S:90 R:80 A:85 D:85 |
| 6 | Confident | Store shared Go/Desktop `hosts.yaml` fixtures in `configs/fixtures/hosts-yaml/` | Matches `configs/` convention for cross-component shared manifests (`configs/gmux/`, `configs/tmux/`) | S:75 R:85 A:80 D:65 |
| 7 | Certain | Isolate MCP execution completely from `default_host` and client host dispatch, keep lifecycle/hooks/recovery local, and preserve explicit `grid mcp tools`/`grid mcp call` targeting | Prevents recursion, cross-host pivoting, and unintended remote redirection of local daemon/hook/recovery commands | S:90 R:80 A:90 D:85 |

7 assumptions (4 certain, 3 confident, 0 tentative).
