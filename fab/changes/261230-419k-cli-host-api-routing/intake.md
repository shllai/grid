# Intake: Run CLI workspace and terminal operations through the host API

**Change**: 261230-419k-cli-host-api-routing
**Created**: 2026-12-30

## Origin

> Plan: Grid Client–Server Architecture (70174c527c42)
> Issue Brief: SHL-171 — B · Run CLI workspace and terminal operations through the host API
> URL: https://linear.app/shllai/issue/SHL-171/b-run-cli-workspace-and-terminal-operations-through-the-host-api
>
> Outcome and acceptance checks:
> Implement explicit local and authenticated remote targets, deadlines and error mapping. Route workspace, layout, import, address resolution, terminal control and `riff` through shared server operations. Isolate MCP execution from client dispatch. Prove consistent IDs, undo history, terminal ownership, stale-target rejection, allowlist enforcement, no recursion or local fallback, and one worker after a retried launch.
>
> Implementation notes:
> Start in app/backend/cmd/grid/{grid,mux_grid,riff,host_dispatch}.go and api/router.go. Keep CLI output and exit codes stable. After an ambiguous timeout reconcile the receipt before retrying. Never replay terminal input. Preserve localhost-only lifecycle operations and explicit MCP targets.
>
> Standalone CLI and default host:
> - From a machine with only `grid`, register a remote VM, set, inspect and clear its default, and operate a workspace with no local server, desktop, gmux or tmux.
> - Reuse `~/.config/grid/hosts.yaml` and the `GRID_CONFIG_DIR` override. Keep existing entries readable. Supply shared fixtures for the desktop covering add, edit, rename, removal and conflicting writes. Keep credentials out of host entries.
> - For host operations, explicit `--host` takes precedence over the configured default. With no default, keep local targeting. Missing, unreachable or incompatible selections must fail before mutation without redirection. A desktop window switch cannot change the CLI default. Keep local hooks, lifecycle and recovery local and preserve explicit MCP targeting.
> - Show the selected host and a useful remedy on failure. Prove the override and an unreachable default with two hosts and a running local server. Test independent client updates against a compatible older server.
>
> Evidence:
> Use one PR against main in shllai/grid. Follow the repository's test and evidence rules using isolated fixtures. Record verification, limits and downstream handoff in the PR. Keep live workspaces untouched.

Upstream context from **SHL-170** (PR #10, merged):
- Headless foreground `gridd` (`app/backend/cmd/gridd`) and transition `grid serve` share `$XDG_STATE_HOME/grid/` (`state.db`, `mux/`, `agent-state/`) and stable IDs (`host_*`, `ws_*`, `tab_*`, `stk_*`, `sfc_*`, `res_*`, `mux_id`).
- `GET /api/health` advertises `serverMode`, `api` (`{current:1, min:1, max:1, header:"X-Grid-Api-Version"}`), `host` (`{id, hostname, os, arch, instanceName, instanceColor, canonicalUrl}`), and live `capabilities` (`headless`, `ui`, `gridStore`, `gmux`, `tmux`, `mcp`, `tunnel`, `codeBridge`, `apiNegotiation`).
- `apiVersionGuardMiddleware` rejects incompatible `X-Grid-Api-Version` headers on mutating `/api/*` requests with HTTP `426 Upgrade Required` fail-closed before touching store state; `gridstore` rejects future `schema_version` writes with HTTP `426`.
- Headless `gridd` intentionally leaves `/mcp` unwired (`capabilities.mcp: false`), so the `grid` CLI cannot rely on `/mcp` to operate headless remote `gridd` hosts.

## Why

Today the `grid` CLI bypasses the Grid host HTTP API for core Grid workspace, import, terminal control, and `riff` operations:

1. **Direct disk & socket coupling breaks standalone and remote CLI usage**: `cmd/grid/grid.go` (`grid import-tmux`), `cmd/grid/mux_grid.go` (`mux send|capture|kill|await|panes`), and `cmd/grid/riff.go` (`runRiffGrid`) call `gridstore.OpenDefaultStore()` and dial local `gmuxd` Unix sockets directly. A standalone machine with only the `grid` binary (no local server, desktop, `gmux`, or `tmux`) cannot operate a remote VM running `gridd`, and local CLI writes can bypass server-side live reconciliation, viewer/ownership tracking, and API version guards.
2. **No configured default host for standalone CLI operation**: `~/.config/grid/hosts.yaml` registers remote hosts, but has no `default_host` field or `grid hosts default` management commands. Users operating a remote VM from a laptop with only `grid` must repeat `--host <name>` on every command, while desktop and CLI need a shared schema and fixtures so desktop window switches never alter the CLI default and concurrent writes never clobber `hosts.yaml`.
3. **`--host` dispatch is coupled to `/mcp` instead of the Grid Host API**: `cmd/grid/host_dispatch.go` routes every `--host` command through `mcpclient` (`/mcp`), which fails against headless `gridd` (`capabilities.mcp: false`), exposes no Grid workspace/layout/terminal/`riff` endpoints, and lacks idempotent launch reconciliation (`op_id` lookup before retry) or strict never-replay semantics for terminal input.
4. **MCP tool-child isolation must stay airtight once client dispatch gains `default_host` and HTTP routing**: If an in-process MCP tool call (`inProcessMCPRunner`) ever consults `default_host`, honors `--host`, or bounces back out to client HTTP dispatch, it would cause recursion, SSRF/pivoting, or cross-host leakage.

Routing CLI workspace, layout, import, address resolution, terminal control, and `riff` operations through shared server operations over the Grid Host HTTP API makes `grid` a true thin client for both local and remote `gridd`/`grid serve` hosts while keeping IDs, undo history, terminal ownership, API negotiation, and MCP isolation consistent across every surface.

## What Changes

### 1. Shared `hosts.yaml` Default Host & Desktop Fixtures (`internal/hosts`, `cmd/grid/hosts.go`, `app/desktop/src/hosts-yaml.ts`)

- **Schema extension (backward-compatible `version: 1`)**:
  - Add optional top-level `default_host` (`yaml:"default_host,omitempty"`) to `hosts.File` (`app/backend/internal/hosts/store.go`) and `HostsYamlFile` (`app/desktop/src/hosts-yaml.ts`):
    ```yaml
    version: 1
    default_host: vm-prod
    hosts:
      - name: vm-prod
        url: https://vm-prod.tail1234.ts.net
        canonical_url: https://vm-prod.tail1234.ts.net
    ```
  - Existing v1 files without `default_host` continue to load unchanged (`DefaultHost == ""` → local targeting).
  - Keep credentials strictly out of host entries: reject embedded URL userinfo (`user:pass@host`) and disallow any credential keys (`token`, `password`, `authorization`, `secret`, `api_key`, etc.) in both Go (`internal/hosts`) and Desktop (`hosts-yaml.ts`) parsers/validators.
  - Validate `default_host` syntax via `ValidateName` when non-empty on `Load`/`Save`.
  - When `hosts.UpdateName` renames the host currently set as `default_host`, atomically update `default_host` to the new name under the same sidecar flock.
  - When `hosts.File.Remove` / `grid hosts remove <name>` removes a host that is currently `default_host`, clear `default_host` atomically (and surface a stderr note when removing the default host via CLI). If `hosts.yaml` was hand-edited so `default_host` points to a missing host name, `Load` preserves visibility of the dangling name (so `grid hosts default` / `grid hosts default --clear` can inspect and repair it), while host target resolution fails closed before any mutation without falling back to localhost.
- **Desktop interoperability & isolation**:
  - Update `app/desktop/src/hosts-yaml.ts` (`parseHostsYaml`, `serializeHostsYaml`, `mutateHostsYaml`) and `app/desktop/src/hosts.ts` to parse, preserve, and round-trip `default_host` on all desktop mutations (add, edit URL/canonicalUrl, rename — updating `default_host` if the renamed entry was the default — removal, and sync).
  - Guarantee that switching the active host window in Desktop (`hosts.json` `activeId`) NEVER modifies `default_host` in `hosts.yaml`.
  - Supply shared cross-language test fixtures under `configs/fixtures/hosts-yaml/` consumed by BOTH Go (`app/backend/internal/hosts/`) and Desktop Node tests (`app/desktop/src/hosts-yaml.test.ts` / `app/desktop/src/hosts.test.ts`), covering:
    - Existing v1 entries without `default_host`
    - Add (direct HTTP/HTTPS and tailnet)
    - Edit (URL and `canonical_url` update)
    - Rename (including renaming the active `default_host`)
    - Removal (including removing the `default_host`)
    - Conflicting writes (name/URL collisions and concurrent/locked write rejection without clobbering disk state)
    - Credential rejection (URL userinfo and forbidden credential fields)
- **`grid hosts default` CLI command (`app/backend/cmd/grid/hosts.go`)**:
  - Add `grid hosts default [<name>] [--clear] [--json]`:
    - `grid hosts default [--json]`: inspect configured default host (prints name and URL, or indicates local default when unset; warns clearly if `default_host` names a missing entry).
    - `grid hosts default <name> [--json]`: validate `<name>` exists in `hosts.yaml` (exit 2 with remedy `grid hosts list` / `grid hosts add <url>` if missing), persist `default_host: <name>` atomically via `hosts.Update`.
    - `grid hosts default --clear [--json]`: clear `default_host` atomically (idempotent if already unset).
    - Reject `<name>` combined with `--clear` as exit-2 usage error.
  - Ensure `grid hosts add`, `list`, `default`, `remove`, and `check` work on a standalone machine with NO local server, NO desktop, NO `gmux`, and NO `tmux` installed.

### 2. Host Target Resolution, Auth, API Negotiation, Deadlines & Error Mapping (`internal/gridclient`, `cmd/grid/host_dispatch.go`)

- **New client package `app/backend/internal/gridclient/`**:
  - Encapsulates host target resolution, HTTP transport, optional authentication, `/api/health` compatibility negotiation, per-operation deadlines, `X-Grid-Api-Version` headers, and structured error mapping.
  - **Target resolution precedence** for host operations:
    1. Explicit `--host <name|http(s)://url>` (highest precedence; overrides `default_host` and local origin).
    2. Configured `default_host` in `~/.config/grid/hosts.yaml` (honoring `GRID_CONFIG_DIR`).
    3. Local server origin (`resolveOrigin(ctx)`: `GRID_HOST`/`GRID_PORT` > `@rk_srv_origin` > `config.yaml` `port` > `http://127.0.0.1:6133`) when neither `--host` nor `default_host` is set.
  - **Selection metadata carried on every client call**: `Target{Source: "flag"|"default"|"local", Name, Origin, CanonicalURL}` so every failure names the selected host and its source.
  - **Fail-closed before mutation (zero fallback / zero redirection)**:
    - Unknown `--host` name, dangling `default_host` name, invalid URL / embedded credentials, unreachable host, TLS error, auth failure (`401`/`403`), or API/schema incompatibility (`426 Upgrade Required` or `CheckAPIVersionCompatibility` mismatch) MUST fail before mutation with NO fallback to local SQLite store, NO fallback to local `gmuxd` sockets, and NO redirection to a running local server.
    - Every error includes the selected host (`<name> (<origin>)` or `<origin>`), selection source (`--host`, `default_host`, or `local`), root cause, and a concrete remedy (e.g., `grid hosts check <name>`, `grid hosts default --clear`, `grid hosts list`, `grid daemon status`, or upgrade/rollback guidance).
  - **Authenticated remote targets (credentials out of `hosts.yaml`)**:
    - Native Tailscale/`tsnet` `WhoIs` identity auth over `https://*.ts.net`.
    - Optional bearer token auth via `GRID_API_TOKEN` env var (never stored in `hosts.yaml`):
      - Client attaches `Authorization: Bearer <token>` when `GRID_API_TOKEN` is set for remote requests (and rejects URL userinfo credentials everywhere).
      - Server (`api/router.go`) adds optional bearer-token middleware when `GRID_API_TOKEN` is configured on the server: validates constant-time `Authorization: Bearer <token>` on `/api/*` (exempting loopback or `GET /api/health` liveness? Wait: keep `GET /api/health` readable OR require auth on mutations/all `/api/*` when configured — specifically, enforce token check on `/api/*` except `GET /api/health` liveness or enforce on all `/api/*` including `/api/grid/*` when `GRID_API_TOKEN` is set, returning `401 Unauthorized` with JSON `{"error":"authentication required","code":"unauthorized"}` so unauthenticated remote callers fail closed before mutation, while leaving default unconfigured local/test servers unaffected).
  - **API version negotiation & independent client updates**:
    - Client sends `X-Grid-Api-Version: 1` on all `/api/*` requests and supports negotiating against `GET /api/health` (`api.CheckAPIVersionCompatibility(clientMin, clientMax, health.API)`).
    - Compatible older servers that omit `api` metadata on `/api/health` (legacy v1 assumption) or advertise an overlapping `[min, max]` range succeed seamlessly (tested explicitly with independent older-server fixtures / version ranges).
    - Incompatible servers (disjoint range or HTTP `426 Upgrade Required` with `incompatible_api_version` or `incompatible_schema_version`) fail closed before mutation with an actionable remedy naming client and server supported versions.
  - **Explicit deadlines & error mapping**:
    - Bounded per-operation timeouts: health/read `10s`, workspace/layout mutations `15s`, tmux import `30s`, terminal send/capture/kill/panes `15s`, await `timeout + 10s` (capped cleanly), `riff` spawn `90s`.
    - Preserve stable CLI exit codes (`0` success, `1` operational / riff precondition, `2` usage/validation, `3` riff subprocess) and `--json` envelope codes (`usage` / `operational` + `reason` + `hint`).

### 3. Shared Server Operations & Host API Endpoints (`app/backend/api/`, `app/backend/internal/gridstore/`, `app/backend/internal/riff/`)

All CLI workspace, layout, import, address resolution, terminal control, and `riff` operations execute through shared server operations backed by `gridstore.Service` and `gmux` (uniform `GET`/`POST` per Constitution IX, all guarded by `apiVersionGuardMiddleware`):

- **Existing Grid workspace/layout/import/resolve routes** (reused directly by CLI):
  - `GET /api/grid/host`
  - `GET /api/grid/resolve` (extended as needed to include resolved terminal ownership/incarnation metadata and reject stale/closed targets cleanly)
  - `POST /api/grid/import-tmux`
  - `POST /api/grid/workspaces`, `POST /api/grid/workspaces/order`, `GET /api/grid/workspaces/{wsId}`, `POST /api/grid/workspaces/{wsId}/update`, `POST /api/grid/workspaces/{wsId}/delete`
  - `POST /api/grid/workspaces/{wsId}/tabs`, `POST /api/grid/workspaces/{wsId}/tabs/order`, `POST /api/grid/workspaces/{wsId}/tabs/{tabId}/update`, `POST /api/grid/workspaces/{wsId}/tabs/{tabId}/close`
  - `POST /api/grid/workspaces/{wsId}/surfaces/add`, `POST /api/grid/workspaces/{wsId}/surfaces/move`, `POST /api/grid/workspaces/{wsId}/surfaces/{surfaceId}/update`, `POST /api/grid/workspaces/{wsId}/surfaces/{surfaceId}/close`
  - `POST /api/grid/workspaces/{wsId}/layout`
  - `POST /api/grid/workspaces/{wsId}/resources/{resId}/respawn`, `POST /api/grid/workspaces/{wsId}/resources/{resId}/attach`
  - `GET /api/grid/workspaces/{wsId}/closed`, `POST /api/grid/workspaces/{wsId}/closed/{closedId}/reopen`
- **New Grid Terminal Control routes (`app/backend/api/grid_terminals.go`)**:
  - `GET /api/grid/terminals?mux_id=...&workspace=...`: lists terminals with `mux_id`, `terminal_id`, `incarnation`, `state`, `title`, `cwd`, `command`, reconciled `agent_state` + `agent_state_duration`, and `viewers` / terminal ownership (`owner_client_id`, `viewer_count`).
  - `POST /api/grid/terminals/capture`: resolves target (`tab_*`, `sfc_*`, `res_*`, `<ws>/<tab_*>`, or `mux_id` + `terminal_id` + optional `expected_incarnation`), validates live ownership/incarnation (rejecting stale/deleted/mismatched targets with `404`/`409` `code: "stale_target"` or `"not_found"`), captures scrollback via server-side `gmux`, enriches CWD, agent state, optional prompt classification, and ownership facts.
  - `POST /api/grid/terminals/send`: resolves target, verifies live target & optional `expected_incarnation` (stale-target rejection), enforces server-side agent-state gate (`active` refuses unless `force`; `waiting` refuses unless `answer` or `force`, returning `409` `code: "agent_busy"` / `"agent_waiting"`), delivers text (`InputText` + optional Enter), raw paste (`InputPaste`), or key tokens (`InputKey`) via server-side `gmux`. **Never idempotently replayed**; if the client experiences an ambiguous network/HTTP timeout, the CLI MUST NOT retry and MUST surface an ambiguous-timeout error telling the caller to inspect with `capture`/`await` before deciding whether to send again.
  - `POST /api/grid/terminals/await`: server-side bounded await loop for target agent state (`until`, `after_active`, `timeout`) with stale/dead terminal detection (`gone` / `stale_target`).
  - `POST /api/grid/terminals/kill`: resolves target, verifies live target & optional `expected_incarnation`, enforces agent-state gate (`active`/`waiting` refuses unless `force`), closes the terminal in `gmuxd`, and reconciles workspace state.
- **New Grid Riff Spawn & Operation Reconciliation routes (`app/backend/api/grid_riff.go`)**:
  - `POST /api/grid/riff`: accepts `op_id` (`op_<ULID>`), `workspace`, `group`, `repo_root`, `where`, `existing_worktree`, `worktree_*`, `tab_title`, `task`, `plan_issue`, `owner`, `marker`, `note`, `agent_preset`, `approval`, `layout`, `count`, `riff_preset`, `panes`, `wt_args`. Executes `riff.SpawnGrid` via the server's `gridstore.Service` and `MuxManager`.
  - **Idempotent launch & one-worker guarantee**:
    - Server guards `op_id` with an in-memory in-flight singleflight map + durable `state.db` `idempotency` persistence (keyed by scope + `op_id` + payload digest).
    - If a retry arrives with the same `op_id` while the first launch is still in-flight, it waits for the single in-flight execution and receives its receipt; if the first launch already committed, it replays the stored receipt (`idempotent_replay: true`) without creating a second worktree, tab, or terminal; if `op_id` is reused with a different payload digest, returns `409` `code: "idempotency_conflict"`.
  - `GET /api/grid/ops/{opId}` (optional `?scope=<wsId|host>`): read-only receipt lookup for ambiguous-timeout reconciliation. Returns `{status: "committed"|"in_flight"|"unknown", result?: ..., idempotent_replay?: true}`.
  - **CLI timeout reconciliation flow**:
    - Before retrying `POST /api/grid/riff` (or any idempotent workspace/layout mutation) after an ambiguous HTTP timeout / connection drop, `gridclient` calls `GET /api/grid/ops/{opId}`.
    - If `committed`: return the reconciled receipt directly (zero duplicate spawn).
    - If `in_flight`: wait/poll briefly until `committed` (or fail if deadline exceeded) — never spawn a second worker.
    - If `unknown`: retry safely with the same `op_id`.
    - Terminal input (`POST /api/grid/terminals/send`) is explicitly excluded from retry/replay.

### 4. CLI Routing Through the Host API (`cmd/grid/{grid,mux_grid,riff,host_dispatch,target_resolve}.go`)

- **`cmd/grid/grid.go` (`grid grid ...`)**:
  - Route `grid grid import-tmux` through `POST /api/grid/import-tmux` on the selected host (no direct `snapshot.CaptureServer` or `gridstore.OpenDefaultStore()` in the CLI!). Keep stdout text and `--json` envelope output stable.
  - Add API-backed subcommands under `grid grid` so a standalone CLI can operate full workspaces, layouts, undo history, and address resolution against a remote VM with no local server/desktop/gmux/tmux:
    - `grid grid host [--json]` (`GET /api/grid/host`)
    - `grid grid workspace create|list|get|update|delete|order` (`/api/grid/workspaces*`)
    - `grid grid tab create|update|close|order` (`/api/grid/workspaces/{wsId}/tabs*`)
    - `grid grid surface add|move|update|close` (`/api/grid/workspaces/{wsId}/surfaces*`)
    - `grid grid layout <wsId> ...` (`POST /api/grid/workspaces/{wsId}/layout`)
    - `grid grid closed list|reopen` (`GET .../closed`, `POST .../closed/{closedId}/reopen`)
    - `grid grid resolve <ref> [--json]` (`GET /api/grid/resolve`)
- **`cmd/grid/mux_grid.go` (`grid mux send|capture|kill|await|panes`)**:
  - Route Grid terminal operations (`--mux`, `tab_*`/`sfc_*`/`res_*`/`<ws>/<tab_*>`, or `GMUX_SOCKET` / remote host targets) through `gridclient` → `/api/grid/terminals/*` on the selected host.
  - Never open `state.db` or dial `gmuxd` sockets directly from the CLI for Grid terminal control; preserve exact stdout text, `--json` receipts, and exit codes.
  - Reject stale targets (`incarnation` mismatch or closed/dead terminal) cleanly with actionable diagnostics.
- **`cmd/grid/riff.go` (`grid riff`)**:
  - Route Grid spawns (`runRiffGrid`) through `gridclient` → `POST /api/grid/riff` with an `op_<ULID>` idempotency key and `GET /api/grid/ops/{opId}` ambiguous-timeout reconciliation.
  - Preserve CLI flags, human stdout line (`spawned <slug>/<tab> (<N> terminals, <wt>) <url>`), `--json` envelope, and exit codes (`0`/`1`/`2`/`3`).
  - When targeting a remote host (`--host` or `default_host`), do NOT require a local git repo from process cwd when `--repo` is supplied for the remote host (validate path shape cleanly and let the remote server validate/resolve the remote repo root).
- **`cmd/grid/host_dispatch.go` & Command Boundary**:
  - Separate **Grid Host API operations** (honoring `--host` > `default_host` > local server) from:
    - **Localhost-only lifecycle, hooks, and recovery operations**: `serve`, `daemon *`, `desktop`, `update`, `upgrade`, `doctor`, `shell-init`, `ports`, `url`, `whoami`, `tailscale`, `code-server`, `openai-mcp`, `telemetry`, `hosts *`, `agent hook`, `agent-hook`, `agent setup`, `agent teardown`, `mux guard`, `tmux-guard`, `mux init-conf`, `mux snapshot *`, `mux reap`, `mux upgrade-tmux`, `context *`, `mcp` (stdio). These NEVER consult `default_host` and reject `--host` with an explicit exit-2 usage error naming why they are local-only.
    - **Explicit MCP commands**: `grid mcp tools [--host ...]` and `grid mcp call <tool> [--host ...]` preserve explicit MCP targeting (only `--host` targets a remote `/mcp`; omitted `--host` targets local `/mcp`, unaffected by `default_host`).
    - **Legacy tmux-only verbs with explicit `--host`**: continue routing through MCP only when `--host` is explicitly supplied, failing closed with a clear message naming the selected host when the target is headless (`capabilities.mcp: false`).

### 5. MCP Execution Isolation & Allowlist Enforcement (`internal/mcp`, `cmd/grid/{host_dispatch,mcp_runner,target_resolve}.go`)

- Inside MCP tool execution (`startedAsMCPToolChild || mcp.IsToolChild(ctx)`):
  - Client host dispatch is strictly disabled: ignore `default_host` in `hosts.yaml`, reject explicit `--host` (exit 2), and reject non-self cross-host URLs/shorthand targets (exit 2) before any host lookup or network dial.
  - Grid operations invoked inside an MCP tool child execute directly against the server's own local API/service (never recursing over remote HTTP or `/mcp`, never falling back across hosts).
  - Preserve and verify `mcp.Table` allowlist & `neverTools` enforcement (`hosts`, `daemon`, `serve`, `desktop`, `update`, `agent setup`, `agent hook`, `mux guard`, `mux init-conf`, `mux upgrade-tmux`, `mcp`, and any unlisted `grid` subcommands remain unreachable via MCP unless explicitly allowlisted).

### 6. Verification & Evidence

- **Backend unit & integration tests (`just test-backend`, `just test-backend-race`)**:
  - Consistent IDs (`host_*`, `ws_*`, `tab_*`, `stk_*`, `sfc_*`, `res_*`, `mux_id`) and undo history (`closed` list + `reopen`) across CLI → HTTP API → `gridstore.Service`.
  - Terminal ownership (`viewers` / `incarnation`) and stale-target rejection on closed/respawned/wrong-incarnation targets.
  - Ambiguous-timeout receipt reconciliation (`GET /api/grid/ops/{opId}`) proving **exactly one worker** after a retried `riff` launch, and proving terminal input (`send`) is **never replayed** after timeout.
  - Authenticated remote targets (valid token succeeds, missing/wrong token rejected `401` before mutation, credentials rejected in `hosts.yaml`).
  - Precedence & fail-closed matrix with two remote hosts + a running local server: explicit `--host` overrides `default_host`, unreachable/missing/incompatible `default_host` fails before mutation without touching the running local server, and clearing `default_host` restores local targeting.
  - Independent client updates against a compatible older server (older `/api/health` without `api` block or older supported range succeeds; incompatible range / HTTP `426` fails closed before mutation).
  - MCP isolation tests: allowlist/`neverTools` enforcement, no recursion when `default_host` is set, `--host` / cross-host target rejection inside MCP tool execution, and explicit `mcp tools`/`mcp call` targeting preserved.
  - Standalone CLI test (isolated `HOME` / `GRID_CONFIG_DIR` / `PATH` with no local server, no desktop, no `gmux`, no `tmux`) registering a remote host, setting/inspecting/clearing default, and operating a remote workspace end-to-end.
- **Desktop tests (`app/desktop`)**:
  - Shared fixture suite in `app/desktop/src/hosts-yaml.test.ts` and `app/desktop/src/hosts.test.ts` proving add, edit, rename, removal, conflicting writes, credential rejection, `default_host` preservation, and that desktop window switches never alter `default_host`.
- **CLI PR evidence (`just demo`)**:
  - Add a CLI demo transcript at `app/backend/tests/demo/cli-host-api.demo` exercising standalone host registration, `hosts default` set/inspect/clear, `--host` override, unreachable default failure, and workspace/terminal routing via the isolated rig, producing Before/After text transcripts for the PR body.

## Affected Memory

- `hexokit/hosts`: (modify) Document `default_host` in `hosts.yaml` v1, `grid hosts default` inspect/set/clear, credential prohibition, rename/remove synchronization, and shared Go/Desktop fixtures.
- `hexokit/api-and-sockets`: (modify) Document `/api/grid/terminals/*`, `POST /api/grid/riff`, `GET /api/grid/ops/{opId}`, optional `GRID_API_TOKEN` bearer auth guard, and API version negotiation for CLI clients.
- `hexokit/agent-messaging`: (modify) Document Grid terminal CLI routing (`grid mux send|capture|kill|await|panes`) and `grid grid *` workspace/layout/import/resolve commands through the Grid Host HTTP API, never-replay send semantics, and stale-target rejection.
- `hexokit/xk-riff`: (modify) Document `grid riff` routing through `POST /api/grid/riff` with `op_id` singleflight/idempotency and `GET /api/grid/ops/{opId}` ambiguous-timeout reconciliation guaranteeing one worker.
- `hexokit/mcp`: (modify) Document MCP execution isolation from `default_host` and client host dispatch, explicit MCP targeting preservation (`mcp tools`/`mcp call`), and allowlist/`neverTools` invariants.
- `hexokit/desktop-shell`: (modify) Document `hosts-yaml.ts` `default_host` round-trip preservation, shared Go/Desktop fixtures, and desktop window-switch isolation from CLI `default_host`.
- `hexokit/architecture/cli`: (modify) Document CLI host-target precedence (`--host` > `default_host` > local), local-only lifecycle/hooks/recovery boundary, and standalone CLI operation without local server/gmux/tmux.

## Impact

- **Backend CLI**: `app/backend/cmd/grid/{grid,mux_grid,riff,host_dispatch,hosts,target_resolve,mcp_client,mcp_runner,root}.go`
- **Backend Client & Hosts Store**: `app/backend/internal/gridclient/` (new), `app/backend/internal/hosts/{store,validate,probe}.go`
- **Backend HTTP API & Store**: `app/backend/api/{router,grid_store,grid_import,grid_terminals,grid_riff,health,version_guard}.go`, `app/backend/internal/gridstore/{service,idempotency,resolve}.go`, `app/backend/internal/riff/grid.go`
- **Backend MCP**: `app/backend/internal/mcp/{policy,exec,server}.go`
- **Desktop Shell**: `app/desktop/src/{hosts-yaml,hosts}.ts` and their test suites
- **Shared Fixtures & CLI Demo**: `configs/fixtures/hosts-yaml/`, `app/backend/tests/demo/cli-host-api.demo`

## Open Questions

- None — all scope boundaries, compatibility invariants, precedence rules, and failure contracts are explicitly specified in the SHL-171 issue brief and Constitution.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Store the CLI default host as an optional top-level `default_host` field in `~/.config/grid/hosts.yaml` (`version: 1`) without bumping the schema version | Brief explicitly requires reusing `~/.config/grid/hosts.yaml` + `GRID_CONFIG_DIR`, keeping existing entries readable, and isolating desktop window switches from the CLI default; `hosts.yaml` v1 already owns the shared host registry | S:85 R:80 A:90 D:85 |
| 2 | Certain | Expose default host management as `grid hosts default [<name>] [--clear] [--json]` | Matches the brief ("set, inspect and clear its default") and existing `grid` clear-flag conventions (`--clear`), with exit-2 validation on unknown host names or conflicting args | S:80 R:85 A:85 D:75 |
| 3 | Confident | Extend `grid grid` (`cmd/grid/grid.go`) alongside `import-tmux` with API-backed subcommands for host, workspace, tab, surface, layout, closed/undo, and resolve operations | Brief requires operating workspaces, layouts, import, and address resolution from a standalone `grid` CLI with no local server/desktop/gmux/tmux; `grid grid` already owns `import-tmux` and is the natural Grid namespace | S:75 R:75 A:80 D:65 |
| 4 | Confident | Support authenticated remote targets via native Tailscale/`tsnet` `WhoIs` plus optional `GRID_API_TOKEN` bearer auth env var (never stored in `hosts.yaml`) | Brief requires authenticated remote targets while keeping credentials out of host entries; env-carried bearer auth complements `tsnet` for direct HTTP(S) VMs without persisting secrets in `hosts.yaml` | S:65 R:75 A:75 D:60 |
| 5 | Certain | Add uniform GET/POST endpoints (`GET /api/grid/terminals`, `POST /api/grid/terminals/{capture,send,await,kill}`, `POST /api/grid/riff`, `GET /api/grid/ops/{opId}`) under `apiVersionGuardMiddleware` | Required by Constitution IX (uniform GET/POST) and SHL-170's fail-closed `X-Grid-Api-Version` guard so all CLI workspace, terminal, and `riff` operations execute as shared server operations | S:85 R:80 A:90 D:80 |
| 6 | Certain | Enforce one-worker retried `riff` launches via `op_<ULID>` singleflight + `state.db` idempotency + `GET /api/grid/ops/{opId}` reconciliation, and forbid retrying/replaying `POST /api/grid/terminals/send` | Explicitly mandated by the brief ("After an ambiguous timeout reconcile the receipt before retrying. Never replay terminal input." and "one worker after a retried launch") | S:90 R:80 A:85 D:85 |
| 7 | Confident | Place shared Go/Desktop `hosts.yaml` fixtures under `configs/fixtures/hosts-yaml/` | `configs/` already holds repo-shared manifests (`configs/gmux/`, `configs/tmux/`); placing shared fixtures there gives both `app/backend` Go tests and `app/desktop` Node tests one canonical source | S:75 R:85 A:80 D:65 |
| 8 | Certain | Strictly isolate MCP tool execution from client dispatch (`default_host` ignored, `--host` and non-self cross-host targets rejected exit 2) and keep lifecycle/hooks/recovery local while preserving explicit `mcp tools`/`mcp call` targeting | Directly mandated by the brief and existing `RK_MCP_TOOL_CHILD` / `mcp.IsToolChild` boundary in `internal/mcp` and `cmd/grid` | S:90 R:80 A:90 D:85 |
| 9 | Confident | Route Grid host operations via `/api/grid/*` (honoring `--host` > `default_host` > local) while keeping legacy tmux-only verbs on explicit `--host` MCP dispatch (failing closed with host + remedy against headless `gridd`) | Reconciles SHL-170's headless `gridd` (`capabilities.mcp: false`) with SHL-171's standalone remote CLI requirement without breaking existing tmux MCP verbs | S:75 R:70 A:80 D:65 |

9 assumptions (5 certain, 4 confident, 0 tentative, 0 unresolved).
