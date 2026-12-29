# Plan: Port SHL-132 multi-account Linear store, org routing & daemon OAuth/key routes to standalone Grid

**Change**: 261229-clt9-port-linear-multi-account-oauth
**Intake**: `intake.md`

## Requirements

### Multi-Account Storage (`internal/apphome`, `internal/linear`)

#### R1: Standalone Grid Multi-Account Credential Store (`linear-accounts.json`)
Standalone Grid (`grid` Go module) SHALL store connected Linear accounts in `$XDG_STATE_HOME/grid/linear-accounts.json` (resolved through `apphome.LinearAccountsPath()` returning `stateLeaf("linear-accounts.json")`, exported via `linear.DefaultAccountsPath()`), written atomically with `fsatomic.WriteFile` at mode `0600` (parent dir `0700`) and guarded by cross-process `filelock.Exclusive` (`linear-accounts.json.lock`) on every read-modify-write and OAuth token refresh (Constitution §II). Each account MUST be keyed by its normalized lowercase Linear organization `urlKey` (`org_slug`, validated against `^[a-z0-9][a-z0-9-]{0,62}$`) and record `org_id`, `org_slug`, `org_name`, `viewer_email` (plus optional `viewer_id`/`viewer_name`), closed-set `auth_kind` (`AccountAuthKind`: `"oauth"` | `"api_key"`, parsed by `ParseAccountAuthKind`), closed-set `source` (`AccountSource`: `"accounts"` | `"env"` | `"legacy_oauth"` | `"legacy_key"`, parsed by `ParseAccountSource`), credentials (`api_key` or `*OAuthCredentials`), and `added_at`/`updated_at` timestamps. `Client.Viewer(ctx)` SHALL query `viewer { id name email organization { id urlKey name } }` and populate `Viewer.Organization`.

- **GIVEN** two Linear organizations `shllai` (OAuth) and `acme` (Personal API key) are connected on standalone Grid
- **WHEN** `UpsertAccount` writes both entries to `$XDG_STATE_HOME/grid/linear-accounts.json`
- **THEN** the file is mode `0600` on disk, retains both entries keyed by `shllai` and `acme`, and concurrent OAuth refreshes for `shllai` re-read disk under `filelock.Exclusive` without losing rotated refresh tokens or clobbering `acme`

#### R2: Legacy Single-Account Backward Compatibility
Standalone Grid SHALL remain fully backward-compatible with `LINEAR_API_KEY`, `LINEAR_OAUTH_CLIENT_ID`, legacy `$XDG_STATE_HOME/grid/linear-oauth.json`, and legacy `$XDG_STATE_HOME/grid/linear-key`. Existing helpers (`ResolveKey`, `ResolveCredential`, `CheckAuth`, `CheckAuthAll`) MUST preserve precedence (`LINEAR_API_KEY` > `linear-oauth.json` > `linear-key`, falling back to `linear-accounts.json` when legacy files and env are absent). In multi-account listings and status views, an active `LINEAR_API_KEY` env var SHALL surface as a non-removable env override (`env_override: true`, `source: "env"`, `removable: false`), and legacy `linear-oauth.json` / `linear-key` files SHALL remain readable when `linear-accounts.json` has no entry superseding them.

- **GIVEN** a host with only `LINEAR_API_KEY` set (or only legacy `linear-key` / `linear-oauth.json` on disk) and no `linear-accounts.json`
- **WHEN** `GET /api/plans`, `GET /api/linear/auth/status`, or `grid plan list` runs
- **THEN** authentication succeeds transparently using the legacy credential and `GET /api/linear/auth/status` reports `configured: true` without ever echoing the secret

### Per-Account Caching, Rate-Limit Isolation & Routing (`internal/linear`, `internal/validate`, `internal/gridstore`, `api/`, `cmd/grid/`)

#### R3: Per-Account `HostCache` and `RateLimitGovernor` Isolation
Standalone Grid SHALL partition `HostCache` and `RateLimitGovernor` per connected account via `linear.MultiHostCache` (aliased `AccountRouter`) so each Linear org owns an independent in-memory cache and rate-limit governor. A `429 Too Many Requests`, GraphQL `RATELIMITED`, or low-budget stretch on one account MUST pause or stretch only that account's partition and SHALL NOT throttle, pause, or degrade reads or probes for any other connected account. Disconnecting an account via `DropAccount(orgSlug)` MUST drop its cache partition, governor, and routing index entries (`slugToOrg`, `teamToOrgs`, `teamsProbed`).

- **GIVEN** two connected accounts `shllai` and `acme` sharing one daemon
- **WHEN** `acme` returns HTTP `429` (`RATELIMITED`) and enters cooldown
- **THEN** `acme`'s governor reports paused (serving stale-while-error where cached), while `shllai`'s `HostCache` and `RateLimitGovernor` remain unpaused and serve fresh Linear queries immediately

#### R4: Project URL Parsing & Qualified Workspace Bindings (`org_slug:project_slug`)
`internal/linear` SHALL provide `ParseProjectRef(raw string) ProjectRef` (`{OrgSlug, SlugID}`) and `FormatBindingRef(orgSlug, slugID string) string`:
- Linear project URL `https://linear.app/<orgSlug>/project/...-<slug>` extracts both `OrgSlug` (normalized lowercase) and `SlugID`.
- Qualified binding `<org_slug>:<slug_id>` extracts both `OrgSlug` and `SlugID`.
- Bare `<slug_id>` or UUID extracts `SlugID` with empty `OrgSlug`.
`ExtractProjectSlug(raw string) string` SHALL remain backward-compatible and strip any `<org_slug>:` prefix or URL path to return the bare `SlugID`.
`internal/validate` (`ValidateOrgSlug`, `ValidatePlanBindingRef`, `ValidatePlanID`), `gridstore.SetPlanProject`, and HTTP plan routes SHALL accept both bare `<slug_id>` and qualified `<org_slug>:<slug_id>` refs, validating `org_slug` against `^[a-z0-9][a-z0-9-]{0,62}$` and `slug_id` against `^[a-zA-Z0-9-]{1,64}$`. When binding a workspace (`grid plan bind` / `POST /api/plans/{id}/bind`), Grid SHALL persist `org_slug:project_slug` whenever the org is known while remaining 100% backward-compatible with legacy bare `<slug>` bindings on read, join, watch, and tick.

- **GIVEN** a workspace bound via `https://linear.app/acme/project/roadmap-a1b2c3d4e5f6` and another workspace with a legacy bare binding `573761b6c268`
- **WHEN** both bindings are saved and read back in Grid SQLite `state.db`
- **THEN** the new binding persists as `acme:a1b2c3d4e5f6`, routes directly to `acme` without probing other accounts, and the legacy bare binding `573761b6c268` continues to validate and resolve cleanly

#### R5: Fan-Out Project Listing & Automatic Org Routing Ladder
`MultiHostCache.ListProjectsAll(ctx)` (backing `GET /api/plans?include_unbound=1` and `grid plan list`) SHALL concurrently fan out cached `ListProjects` calls across all connected accounts, attach `org_slug` and `org_name` to every `ProjectSummary` (and `planRow` / `planProjectView` on `/api/plans` and `/api/plans/{id}`), degrade gracefully per-account if one account fails while others succeed, and update an in-memory thread-safe routing index mapping `slugId` / `projectID` → `org_slug` and `teamKey` → sorted unique `[]org_slug`.
For bare `<slugId>` or `<TEAM-123>` lookups without an explicit account or URL org:
1. Prefer an explicit `--account <org>` / `?account=<org>` when supplied (`ErrAccountNotFound` if unknown).
2. Prefer `<orgSlug>` extracted from a Linear project URL or a bound workspace's qualified `org_slug:project_slug`.
3. Consult the in-memory `slugId → org_slug` or `teamKey → []org_slug` index (probing all unprobed active accounts via `ListTeams` before accepting a single-org `teamToOrgs` match so collisions never slip past partial graph indexing).
4. On cold-start index miss, run a bounded parallel probe across connected accounts **once**, populate the index, and route automatically when exactly one account matches.
5. When two or more connected accounts collide on the same `teamKey` (e.g., `ENG` in both `shllai` and `acme`), MUST fail closed with a typed `AmbiguousAccountError` (`ErrAmbiguousAccount`) naming the colliding orgs and instructing the caller to pass `--account <org>` (HTTP `409 Conflict` on HTTP routes).

- **GIVEN** two connected accounts `shllai` (team `SHL`, team `ENG`) and `acme` (team `ACM`, team `ENG`) on a cold daemon
- **WHEN** a caller resolves `ACM-42` or bare project slug `a1b2c3d4e5f6` (owned by `acme`) without `--account`
- **THEN** a single parallel cold-start probe populates the index and routes directly to `acme`, and subsequent calls hit the index with zero extra probe requests
- **AND** when a caller resolves `ENG-7` without `--account`, it returns `ErrAmbiguousAccount` listing `acme, shllai` and requiring `--account <org>`

#### R6: Daemon Background Polling & Tick Partitioning
`api/plans_watch.go` (`planWatcher.probePlans`) and `cmd/grid/plan_tick.go` (`batchProbeBoundPlans`, `daemonAwarePlanLinearClient`) SHALL resolve each bound plan's account and batch `ProbeBatch` per account partition on that account's `*HostCache`, so each org batches its own aliased GraphQL revision probes under its own `RateLimitGovernor`. No `ChannelGrid`/`ChannelStable` dual-channel branches SHALL be reintroduced (standalone Grid is unconditionally Grid-native).

- **GIVEN** two bound Grid workspaces whose plans belong to `shllai` and `acme` respectively
- **WHEN** `planWatcher` or `HostLoop` runs a batch probe pass
- **THEN** `shllai` plans probe through `shllai`'s `HostCache`/`RateLimitGovernor` and `acme` plans probe through `acme`'s `HostCache`/`RateLimitGovernor`

### Daemon HTTP Auth Routes (`api/linear_auth.go`, `api/router.go`)

#### R7: Write-Only Secret Status, API Key Setup, and Account Removal Routes
The daemon SHALL expose uniform `GET`/`POST` routes (Constitution §IX) that NEVER return raw API keys, OAuth access tokens, refresh tokens, or PKCE verifiers in any response body, error message, or log line:
- `GET /api/linear/auth/status`: returns `configured`, `env_override`, `oauth_client_id_configured`, and `accounts[]` containing `org_id`, `org_slug`, `org_name`, `viewer_email`, `viewer_name`, `auth_kind` (`"oauth"` | `"api_key"`), `source` (`"accounts"` | `"env"` | `"legacy_oauth"` | `"legacy_key"`), `removable`, optional OAuth `expires_at`/`has_refresh_token`/`expired`, and live per-account `rate_limit` (`RateLimitState`).
- `POST /api/linear/auth/key`: accepts `{"api_key": "<key>"}` (or fallback `"key"`, 64 KiB body cap), validates key syntax (`400`), verifies live against Linear `viewer { id name email organization { id urlKey name } }` (`401` rejected, `502` upstream error), saves `0600` in `linear-accounts.json` under discovered `org_slug`, invalidates that account's cache partition, notifies `plans` SSE subscribers, and returns `200 OK` with saved account metadata (zero secret echoed).
- `POST /api/linear/auth/remove`: accepts `{"org_slug": "<slug>"}`, removes the account from `linear-accounts.json` under lock, drops its `HostCache`/`RateLimitGovernor` partition and index entries, notifies `plans` SSE subscribers, and returns `200 OK` with updated status (`400` invalid slug, `404` if not found, `409` if targeting the read-only `LINEAR_API_KEY` env override).

- **GIVEN** a running Grid daemon with a mock Linear GraphQL server
- **WHEN** a client sends `POST /api/linear/auth/key` with a valid Personal API key, then `GET /api/linear/auth/status`, then `POST /api/linear/auth/remove`
- **THEN** the account is saved `0600` under its discovered `org_slug`, `status` returns org metadata + live rate-limit state with zero raw secrets anywhere in responses, and `remove` deletes the account and drops its cache partition

#### R8: Daemon OAuth 2.0 PKCE Start, Callback, and Manual Completion Routes
The daemon SHALL expose three OAuth 2.0 PKCE (`S256`) routes (Constitution §IX uniform `GET`/`POST`, write-only secrets):
- `POST /api/linear/auth/oauth/start`: resolves `client_id` as request body `client_id` > `LINEAR_OAUTH_CLIENT_ID` > `settings.Load().LinearOAuthClientID` (`400` if absent), generates RFC 7636 PKCE (`verifier`, `S256` `challenge`) and CSRF `state`, records a bounded (64 max), TTL-expiring (10 min), single-use pending flow in memory, derives callback `redirect_uri` as explicit validated body `redirect_uri` else `<origin>/api/linear/auth/oauth/callback` from the incoming request (`X-Forwarded-Proto`/TLS + `r.Host`, working for both `https://<host>.ts.net` and localhost), and returns `{"authorize_url", "state", "redirect_uri", "expires_at"}` (never returning `code_verifier`).
- `GET /api/linear/auth/oauth/callback`: atomically consumes single-use `state` (`400` on missing/unknown/expired state), exchanges `code` + `code_verifier` + `redirect_uri` + `client_id` at Linear's OAuth token endpoint, queries `Viewer` for org metadata, persists `0600` in `linear-accounts.json` under `org_slug`, invalidates caches, notifies `plans` SSE subscribers, and responds with `302 Found` to `/?settings=connections` (or clean self-closing popup HTML posting non-secret `{type: "hexokit:linear-oauth", ...}` to `window.opener` when `popup: true` was requested on start; safe error redirect/HTML on OAuth error).
- `POST /api/linear/auth/oauth/complete`: accepts `{"state", "code"}` or `{"callback_url"}` for restricted redirect-URI orgs, executes the identical state verification, PKCE token exchange, `Viewer` org discovery, `0600` persistence, cache invalidation, and SSE notification, returning `200 OK` with connected account metadata (zero secrets).

- **GIVEN** a Grid daemon behind a remote Tailscale HTTPS origin `https://box.ts.net` (or localhost)
- **WHEN** a client calls `POST /api/linear/auth/oauth/start` (with `Host: box.ts.net`, `X-Forwarded-Proto: https`) and completes via either `GET /api/linear/auth/oauth/callback?code=...&state=...` or `POST /api/linear/auth/oauth/complete`
- **THEN** `authorize_url` contains `redirect_uri=https://box.ts.net/api/linear/auth/oauth/callback` and `code_challenge_method=S256`, callback exchanges the code with the stored `code_verifier`, stores tokens `0600` under discovered `org_slug`, rejects any replay of the consumed `state`, and redirects to `/?settings=connections` (or returns safe popup close HTML / JSON metadata)

### CLI Interoperability & Shared-Edit Boundaries (`cmd/grid/plan*.go`, `cmd/grid/doctor.go`)

#### R9: Multi-Account `grid plan auth`, `grid plan list`, `--account`, and `grid doctor`
`grid plan auth` subcommands SHALL interoperate cleanly with `linear-accounts.json` and legacy credentials without ever printing raw secrets, using `grid` (never `xk` or `xk-grid`) in ported/modified help, examples, and remediation copy:
- `grid plan auth status [--account <org>] [--verify] [--json]`: reports connected accounts (org slug/name, viewer email, auth kind, source, expiry, refresh status, env override), optionally filtered by `--account <org>` and live-verified with `--verify`.
- `grid plan auth login [--client-id <id>] [--port <n>] [--redirect-uri <url>] [--no-browser] [--timeout <dur>] [--json]`: runs loopback OAuth 2.0 PKCE, queries `Viewer` to discover org metadata, and saves into `linear-accounts.json` keyed by `org_slug` (preserving other connected accounts).
- `grid plan auth set <api-key | -> [--account <org>] [--verify] [--json]`: saves into `linear-accounts.json` when `--verify` (discovering `org_slug` via `Viewer`) or `--account <org>` is passed, and preserves offline compatibility with `linear-key` when called bare with no `--account`/`--verify` (so offline demo `linear-rationing-oauth.demo` continues passing).
- `grid plan auth clear [--account <org>] [--json]`: removes only `<org>` from `linear-accounts.json` when `--account` is specified; removes all accounts in `linear-accounts.json` AND clears legacy `linear-oauth.json` and `linear-key` when omitted.
- `grid plan list [--account <org>] [--json]`: fans out across all connected accounts (or filters to `--account <org>`), attaches `org_slug`/`org_name`, and renders an org column when multiple accounts exist.
- Plan read/write subcommands (`show`, `frontier`, `tick`, `bind`, `init`, `inbox`, `answer`, `reject`, `clear`, `result`, `issue`, `propose`, `retry`, `policy`, `map`, `chart`) SHALL support optional `--account <org>` and route automatically via the routing ladder.
- `grid doctor` (`linearDoctorCheck()` ONLY) SHALL report multi-account Linear auth status cleanly with `grid plan auth login` / `grid plan auth set -` remediation hints and zero secret printing.

- **GIVEN** two connected accounts `shllai` and `acme` in `linear-accounts.json`
- **WHEN** running `grid plan auth status --json`, `grid plan auth status --account acme --json`, `grid plan list --json`, and `grid plan auth clear --account acme --json`
- **THEN** `status` lists both orgs with zero secret leakage, `--account acme` filters to `acme`, `plan list` returns projects from both orgs tagged with `org_slug`/`org_name`, and `clear --account acme` removes only `acme` while leaving `shllai` intact

#### R10: Sibling-Port Shared-Edit Isolation (`SHL-166`) & Read-Only Source Discipline
To guarantee clean coexistence with sibling port `SHL-166` (SHL-129 UI/qualification port):
1. `app/backend/cmd/grid/doctor.go` MUST edit ONLY `linearDoctorCheck()` — no edits to `gmuxdCheck()`, `tmux` check ordering, or any other doctor check.
2. `app/backend/cmd/grid/doctor_test.go` MUST NOT be modified — `TestLinearDoctorCheck_MultiAccountSummary` MUST live in a dedicated `app/backend/cmd/grid/doctor_linear_test.go`.
3. `docs/memory/hexokit/api-and-sockets.md` (hydrated in the hydrate stage) MUST edit ONLY the frontmatter `description` (line 3), `/api/plans*` rows, and the six new `/api/linear/auth/*` rows — no edits to `/api/health` or `gmux`/`tmux` health capability sections.
4. `/home/ubuntu/code/shllai/hexokit` and its worktrees MUST remain completely untouched (read-only inspection only).

- **GIVEN** the final git diff against `origin/main`
- **WHEN** inspecting changed hunks in `doctor.go`, `doctor_test.go`, `doctor_linear_test.go`, and `docs/memory/hexokit/api-and-sockets.md`
- **THEN** `doctor_test.go` has zero diff, `doctor.go` only touches `linearDoctorCheck()`, `doctor_linear_test.go` holds the linear doctor tests, and `api-and-sockets.md` touches only frontmatter line 3, `/api/plans*`, and `/api/linear/auth/*`

### Testing & Verification

#### R11: Race-Clean Verification Suite (Zero Live Linear Calls)
All touched packages (`./api/...`, `./cmd/grid/...`, `./internal/apphome/...`, `./internal/gridstore/...`, `./internal/linear/...`, `./internal/validate/...`) SHALL pass `go test -race` using mock/fake Linear GraphQL and OAuth servers only (zero live Linear calls), along with `just lint` (0 issues), `just test-backend`, and `just test-demo`.

- **GIVEN** the ported implementation on standalone `shllai/grid`
- **WHEN** running `just lint`, `go test -race ./api/... ./cmd/grid/... ./internal/apphome/... ./internal/gridstore/... ./internal/linear/... ./internal/validate/...`, `just test-backend`, and `just test-demo`
- **THEN** every command exits `0` with 0 lint issues, 0 races, and 0 live Linear network calls

### Design Decisions

#### Partitioned MultiHostCache over Single-Tenant HostCache
**Decision**: Wrap existing `HostCache` inside a per-account coordinator (`MultiHostCache` / `AccountRouter`) rather than refactoring `HostCache`'s internal maps to composite keys.
**Why**: Preserves `HostCache`'s singleflight, TTL, `ProbeBatch`, and `RateLimitGovernor` invariants intact per org, guarantees strict cross-org rate-limit isolation by construction, and keeps existing `HostCache` unit tests passing unchanged.
**Rejected**: Composite `(org, key)` maps inside one `HostCache` with a shared governor — risked leaking rate-limit cooldowns across orgs and complicating single-account callers.
*Introduced by*: 261229-clt9-port-linear-multi-account-oauth

#### Qualified `org_slug:project_slug` Bindings with Legacy Bare-Slug Compatibility
**Decision**: Persist `org_slug:project_slug` in Grid SQLite `workspaces.plan_project_slug` (and tmux `@rk_srv_plan_project` where legacy seams exist) when the org is known, while continuing to accept and resolve legacy bare `<slug>` strings everywhere.
**Why**: Eliminates cold-start probing for bound workspaces and avoids any SQLite schema migration or breaking change to existing bindings.
**Rejected**: Adding a separate `plan_org_slug` SQLite column — doubles storage touchpoints and requires schema migration code.
*Introduced by*: 261229-clt9-port-linear-multi-account-oauth

#### Daemon-Owned In-Memory PKCE Pending-Flow Table
**Decision**: Hold pending OAuth 2.0 PKCE `{state → verifier, client_id, redirect_uri, popup, expires_at}` strictly in daemon memory with a 10-minute TTL (capped at 64 entries) and single-use consumption.
**Why**: Complies with Constitution §II (ephemeral in-flight process state dies cleanly on restart; short-lived PKCE verifiers never touch disk) and guarantees one-time CSRF state verification across both `/oauth/callback` and `/oauth/complete`.
**Rejected**: Persisting pending PKCE verifiers to disk — unnecessarily expands secret surface on disk for a 10-minute interactive flow.
*Introduced by*: 261229-clt9-port-linear-multi-account-oauth

## Tasks

### Phase 1: Setup & Path/Validation Primitives

- [x] T001 [P] Port `LinearAccountsPath()` (`stateLeaf("linear-accounts.json")`) into `app/backend/internal/apphome/apphome.go` and test coverage in `app/backend/internal/apphome/apphome_test.go` from `1df966f90` adapted to standalone Grid (`grid` home name, no dual-channel branches) <!-- R1 -->
- [x] T002 [P] Port `ValidateOrgSlug` and qualified `<org_slug>:<slug_id>` support in `ValidatePlanID` / `ValidatePlanBindingRef` into `app/backend/internal/validate/validate.go` and `app/backend/internal/validate/validate_test.go`, plus `ProjectRef`, `ParseProjectRef`, `FormatBindingRef`, and backward-compatible `ExtractProjectSlug` into `app/backend/internal/linear/parse.go` and `app/backend/internal/linear/parse_test.go` <!-- R4 -->
- [x] T003 [P] Port `Organization` on `Viewer` and `OrgSlug`/`OrgName` on `ProjectSummary` in `app/backend/internal/linear/types.go`, and update `Client.Viewer` GraphQL query in `app/backend/internal/linear/client.go` and `app/backend/internal/linear/client_test.go` to select `organization { id urlKey name }` <!-- R1 -->

### Phase 2: Core Implementation (`internal/linear`, `internal/gridstore`)

- [x] T004 Port multi-account credential store into `app/backend/internal/linear/accounts.go`, `app/backend/internal/linear/accounts_test.go`, `app/backend/internal/linear/auth.go`, and `app/backend/internal/linear/oauth.go` using `grid/internal/...` imports (`AccountAuthKind`, `AccountSource`, `AccountStore` with mode `0600` `fsatomic.WriteFile` + `filelock.Exclusive`, `AccountOAuthTokenSource`, `ExchangeOAuthCode` deduplication, `RedactSecrets`, and full legacy `LINEAR_API_KEY` / `linear-oauth.json` / `linear-key` compatibility) <!-- R1 -->
- [x] T005 Port per-account partitioned `MultiHostCache` (`AccountRouter`) and automatic org routing into `app/backend/internal/linear/router.go` and `app/backend/internal/linear/router_test.go` using `grid/internal/...` imports (per-account `*HostCache` + `*RateLimitGovernor`, concurrent `ListProjectsAll`, thread-safe `slugToOrg`/`teamToOrgs`/`teamsProbed` index, complete `ListTeams` collision check in `ResolveIssueAccount`, cold-start parallel probe, `AmbiguousAccountError`, `InvalidateAccount`, `DropAccount`) <!-- R3 -->
- [x] T006 [P] Port qualified `org_slug:project_slug` persistence and lookup into `app/backend/internal/gridstore/plan_links.go` and `app/backend/internal/gridstore/plan_links_test.go` (backward-compatible with bare slugs) <!-- R4 -->

### Phase 3: Integration — Daemon HTTP Routes, Plan Handlers & Standalone Grid CLI

- [x] T007 Port daemon HTTP Linear auth routes into `app/backend/api/linear_auth.go` and register all six `GET`/`POST` routes in `app/backend/api/router.go` using `grid/internal/...` imports (`GET /api/linear/auth/status`, `POST /api/linear/auth/key`, `POST /api/linear/auth/oauth/start`, `GET /api/linear/auth/oauth/callback`, `POST /api/linear/auth/oauth/complete`, `POST /api/linear/auth/remove`, Tailscale HTTPS & localhost origin derivation, bounded single-use PKCE table, write-only redaction) <!-- R7 -->
- [x] T008 Port multi-account `MultiHostCache` integration into `app/backend/api/plans.go`, `app/backend/api/plans_view.go`, `app/backend/api/plans_watch.go`, `app/backend/api/plans_artifacts.go`, and `app/backend/api/plans_chart.go` keeping standalone Grid's unconditional `useGridPlans()` (no `ChannelGrid`/`ChannelStable` branches), concurrent `/api/plans` fan-out with `org_slug`/`org_name` and mixed bare/qualified dedupe, qualified `org_slug:project_slug` bind + partition invalidation, `?account=` routing + `409` on `ErrAmbiguousAccount`, and per-account `planWatcher` `ProbeBatch` <!-- R5 -->
- [x] T009 Port HTTP handler tests into `app/backend/api/linear_auth_test.go` and `app/backend/api/plans_grid_test.go` covering all `/api/linear/auth/*` routes (status, key validation + write-only redaction, OAuth PKCE start/callback/complete for Tailscale HTTPS & localhost origins, popup vs redirect, state replay rejection, remove + partition drop), multi-org `/api/plans` fan-out, rate-limit isolation, qualified bindings, and `LINEAR_API_KEY` backward compatibility <!-- R8 -->
- [x] T010 Port CLI & daemon wiring into `app/backend/cmd/grid/serve.go`, `app/backend/cmd/grid/plan.go`, `app/backend/cmd/grid/plan_clear.go`, `app/backend/cmd/grid/plan_clear_daemon.go`, `app/backend/cmd/grid/plan_clear_sweep.go`, `app/backend/cmd/grid/plan_policy.go`, `app/backend/cmd/grid/plan_propose.go`, `app/backend/cmd/grid/plan_retry.go`, `app/backend/cmd/grid/plan_tick.go`, and ONLY `linearDoctorCheck()` in `app/backend/cmd/grid/doctor.go` — using `grid` CLI strings (never `xk`/`xk-grid`) and zero `ChannelGrid`/`ChannelStable` branches <!-- R9 -->
- [x] T011 Port CLI unit tests into `app/backend/cmd/grid/plan_test.go`, `app/backend/cmd/grid/plan_tick_test.go`, and a dedicated new `app/backend/cmd/grid/doctor_linear_test.go` (do NOT modify `app/backend/cmd/grid/doctor_test.go`) covering multi-account `grid plan auth`, `grid plan list`, automatic routing & `teamKey` collision, qualified bindings, legacy compatibility, and `TestLinearDoctorCheck_MultiAccountSummary` <!-- R10 -->

### Phase 4: Verification & Polish

- [x] T012 Run `just lint` (0 issues), `go test -race` on `./api/...`, `./cmd/grid/...`, `./internal/apphome/...`, `./internal/gridstore/...`, `./internal/linear/...`, `./internal/validate/...`, `just test-backend`, and `just test-demo`; verify `SHL-166` shared-edit boundaries (`doctor_test.go` untouched, `doctor.go` only `linearDoctorCheck()`) and that `/home/ubuntu/code/shllai/hexokit` is clean/untouched <!-- R11 -->

## Execution Order

- Phase 1 (T001, T002, T003) runs first (parallelizable) and unlocks Phase 2.
- T004 blocks T005 (`router.go` consumes `AccountStore` and `AccountOAuthTokenSource`); T006 depends on T002.
- T005 blocks T007, T008, and T010; T009 depends on T007 and T008; T011 depends on T010.
- T012 runs last after all implementation and tests are complete.

## Acceptance

### Functional Completeness

- [x] A-001 R1: `apphome.LinearAccountsPath()` resolves `$XDG_STATE_HOME/grid/linear-accounts.json`, `Client.Viewer` queries `organization { id urlKey name }`, and `linear.AccountStore` persists multiple org-keyed accounts atomically at mode `0600` under cross-process `filelock.Exclusive`
- [x] A-002 R2: Legacy `LINEAR_API_KEY`, `LINEAR_OAUTH_CLIENT_ID`, `linear-oauth.json`, and `linear-key` remain fully functional across single-account helpers, daemon routes, and CLI commands
- [x] A-003 R3: `MultiHostCache` / `AccountRouter` partitions `HostCache` and `RateLimitGovernor` per account so rate-limiting one org never pauses or stretches another, and `DropAccount` removes the account's partition and index entries
- [x] A-004 R4: `ParseProjectRef` extracts `<orgSlug>` and `<slugId>` from Linear project URLs and `<org_slug>:<slug_id>` refs, `ExtractProjectSlug` stays backward-compatible, and Grid SQLite `state.db` workspace bindings persist `org_slug:project_slug` while reading legacy bare slugs seamlessly
- [x] A-005 R5: `GET /api/plans` and `grid plan list` fan out cached `ListProjects` across all connected accounts, attach `org_slug`/`org_name`, maintain in-memory `slugId → org_slug` and `teamKey → []org_slug` indexes, probe cold-start misses in parallel once, and return `ErrAmbiguousAccount` only when ≥2 connected orgs collide on a `teamKey`
- [x] A-006 R6: `planWatcher.probePlans`, `batchProbeBoundPlans`, and `daemonAwarePlanLinearClient` partition probes and cached reads per account's `HostCache` and `RateLimitGovernor` with zero `ChannelGrid`/`ChannelStable` dual-channel branches
- [x] A-007 R7: `GET /api/linear/auth/status`, `POST /api/linear/auth/key`, and `POST /api/linear/auth/remove` are registered on chi router using uniform `GET`/`POST`, validate keys via `viewer`, expose live per-account rate-limit state, invalidate caches on mutation, and never return raw secrets
- [x] A-008 R8: `POST /api/linear/auth/oauth/start`, `GET /api/linear/auth/oauth/callback`, and `POST /api/linear/auth/oauth/complete` implement PKCE (`S256`) with single-use TTL state, origin-derived callback URLs (supporting Tailscale HTTPS and localhost), redirect/popup completion, and manual-paste completion
- [x] A-009 R9: `grid plan auth status/login/set/clear` (`--account <org>`), `grid plan list`, `--account` routing on plan subcommands, and `grid doctor` interoperate cleanly with multi-account storage using standalone `grid` CLI strings

### Behavioral Correctness

- [x] A-010 R1: Concurrent OAuth token refresh for one account in `linear-accounts.json` re-reads disk under `filelock.Exclusive`, preserves rotated refresh tokens, and never clobbers sibling accounts
- [x] A-011 R5: Binding a workspace via a Linear project URL or resolved project stores `org_slug:project_slug`, and subsequent reads/ticks route straight to that org without cross-org probing
- [x] A-012 R7: `POST /api/linear/auth/remove` returns `409` for the read-only `LINEAR_API_KEY` env override, `404` for an unknown `org_slug`, and `200` + dropped cache partition for a stored account
- [x] A-013 R10: Sibling-port shared-edit boundaries are respected: `app/backend/cmd/grid/doctor_test.go` is untouched, `app/backend/cmd/grid/doctor.go` edits only `linearDoctorCheck()`, `app/backend/cmd/grid/doctor_linear_test.go` holds `TestLinearDoctorCheck_MultiAccountSummary`, and `/home/ubuntu/code/shllai/hexokit` is unmodified

### Scenario Coverage

- [x] A-014 R3: Test proves HTTP `429` / `RATELIMITED` on account `acme` leaves account `shllai` unpaused and serving fresh queries
- [x] A-015 R5: Test proves cold-start bare `<slugId>` and `<TEAM-123>` resolve in one parallel probe, cache hits skip probing, and colliding `teamKey` across two orgs fails with `ErrAmbiguousAccount` resolved by `--account <org>`
- [x] A-016 R8: Test proves OAuth PKCE start/callback and start/complete flows end-to-end against mock Linear OAuth + GraphQL servers (both `https://<host>.ts.net` and localhost origins, popup vs redirect, and replayed/expired state rejection)
- [x] A-017 R2: Test proves `LINEAR_API_KEY` env override and legacy `linear-oauth.json` / `linear-key` continue working cleanly alongside multi-account code
- [x] A-018 R11: `just lint` (0 issues), `go test -race` on `./api/...`, `./cmd/grid/...`, `./internal/apphome/...`, `./internal/gridstore/...`, `./internal/linear/...`, `./internal/validate/...`, `just test-backend`, and `just test-demo` all pass with zero live Linear calls

### Edge Cases & Error Handling

- [x] A-019 R5: When one connected account fails or is rate-limited during `ListProjectsAll`, healthy accounts' projects are still returned without failing the whole list
- [x] A-020 R8: `GET /api/linear/auth/oauth/callback` handles Linear `?error=...` responses and missing/unknown/expired `state` safely without panicking or leaking secrets
- [x] A-021 R4: Invalid `org_slug` or traversal/control-char strings in `<org_slug>:<slug_id>` or `POST /api/linear/auth/remove` are rejected with `400`

### Code Quality

- [x] A-022 Pattern consistency: Ported Go code uses `grid/internal/...` imports, closed-set typed enums (`Parse*` + `exhaustive` compliance), and standalone Grid conventions with zero `ChannelGrid`/`ChannelStable` conditionals
- [x] A-023 No unnecessary duplication: Existing `fsatomic.WriteFile`, `filelock.Exclusive`, `HostCache`, `RateLimitGovernor`, `GeneratePKCE`, `GenerateOAuthState`, `ExchangeOAuthCode`, and `RedactSecrets` utilities are reused rather than duplicated
- [x] A-024 Disposable daemon (Constitution §II): All account credentials persist atomically to `$XDG_STATE_HOME/grid/linear-accounts.json` before acknowledgement; all caches, governors, routing indexes, and pending PKCE flows remain strictly in memory
- [x] A-025 Uniform HTTP verbs (Constitution §IX): Every new endpoint under `/api/linear/auth/*` uses only `GET` or `POST`

### Security

- [x] A-026 R7: Automated tests assert that no raw API key, OAuth `access_token`, OAuth `refresh_token`, or PKCE `code_verifier` appears in any HTTP response, error message, or CLI stdout/stderr across `/api/linear/auth/*` and `grid plan auth`

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/backend/cmd/grid/plan_tick.go:695-705` (`servePlanLinear`) and `app/backend/cmd/grid/serve.go:376` (`daemonPlanCacheFn = apiServer.PlanCache`) — production `grid serve` now routes all daemon plan ticks and probes through `daemonPlanRouterFn = apiServer.PlanRouter`; once `TestDaemonPlanTickSharesHostCacheAndBatchedProbes` migrates to `daemonPlanRouterFn`, `servePlanLinear` and the single-tenant `daemonPlanCacheFn` fallback branches in `plan_tick.go` can be removed.
- `app/backend/api/plans.go:125-128,209-219` (`Server.SetPlanLinear`, `Server.PlanCache`, `Server.PlanGovernor`) — no longer called in production `grid serve`; retained solely as test seams for pre-existing single-tenant `api/plans*_test.go` suites and removable if those suites migrate to `SetLinearAccountStore`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Reuse `HostCache` and `RateLimitGovernor` unchanged per org inside `MultiHostCache` / `AccountRouter` in `internal/linear/router.go` | Keeps existing single-tenant cache tests green and guarantees per-org rate-limit isolation by construction | S:90 R:85 A:95 D:90 |
| 2 | Certain | Keep `SetPlanLinear` test seam working in `api/plans.go` alongside the multi-account router seam so all existing `plans*_test.go` tests pass without churn | Avoids breaking existing API tests while production `grid serve` and multi-account tests wire the full `AccountRouter` | S:85 R:90 A:95 D:90 |
| 3 | Confident | Accept `"api_key"` (and fallback `"key"` when `"api_key"` is empty) on `POST /api/linear/auth/key`, rejecting when both are empty or malformed | Matches `1df966f90` contract and avoids friction with callers mirroring `/api/openai-mcp/key` | S:75 R:90 A:85 D:80 |
| 4 | Confident | Cap in-memory pending PKCE OAuth flows on the daemon at 64 entries with a 10-minute TTL, evicting expired entries on insert/lookup | Bounds memory from abandoned starts while supporting concurrent browser tabs (matches `1df966f90`) | S:80 R:95 A:90 D:85 |
| 5 | Certain | Keep `grid plan auth set` offline-compatible when called bare (no `--account` or `--verify`) by writing legacy `linear-key`, while `--verify` or `--account <org>` writes `linear-accounts.json` | Preserves offline `linear-rationing-oauth.demo` with zero live Linear calls while enabling full multi-account CLI setup | S:85 R:85 A:90 D:85 |

5 assumptions (3 certain, 2 confident, 0 tentative).
