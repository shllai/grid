# Intake: Port SHL-132 multi-account Linear store, org routing & daemon OAuth/key routes to standalone Grid

**Change**: 261229-clt9-port-linear-multi-account-oauth
**Created**: 2026-12-29

## Origin

Initiated from Plan Machine issue `SHL-165` (`PG11 · Port SHL-132 (#1578) multi-account Linear store, org routing & daemon OAuth/key routes to grid/main`) under Plan `Pure HexoMux hexokit-grid (6b716d6d3be3)` targeting standalone `shllai/grid` branch `main` (forked from `hexokit:grid` at `9201ff638` and converted to standalone `shllai/grid:main` in `5ac15ac76`, PR #1 / `SHL-139`). One-shot issue brief with full source commit reference, standalone Grid identity adaptations, and sibling-port shared-edit coordination rules.

> Port **SHL-132** (`shllai/hexokit#1578`, commit `1df966f9044a6ebdfb8fbd5cc652a57f0b7a3fa6` on `hexokit:grid` after fork point `9201ff638`) onto standalone `shllai/grid` **branch** `main` (currently `5ac15ac76`).
>
> Source Reference: Inspect the source commit directly from `/home/ubuntu/code/shllai/hexokit` (`git -C /home/ubuntu/code/shllai/hexokit show 1df966f9044a6ebdfb8fbd5cc652a57f0b7a3fa6`). **Do NOT modify** `/home/ubuntu/code/shllai/hexokit` **or its worktrees.** Work only in this `shllai/grid` worktree targeting `shllai/grid:main`.
>
> Port all 43 non-change-metadata files from `1df966f90` cleanly to standalone Grid conventions (`grid` Go module, `app/backend/cmd/grid/*`, `grid` CLI strings, `$XDG_STATE_HOME/grid/linear-accounts.json` via `apphome.LinearAccountsPath()`, zero `ChannelGrid`/`ChannelStable` dual-channel branches), while respecting shared-edit boundaries with sibling port `SHL-166`.

## Why

Standalone `shllai/grid:main` forked from `hexokit:grid` at `9201ff638` (`SHL-131` — single-account OAuth PKCE, `HostCache`, `RateLimitGovernor`, batched probes) before `SHL-132` (`1df966f90`, PR #1578) merged onto `hexokit:grid`. As a result, standalone Grid currently lacks:

1. **Multi-account Linear credential storage**: Engineers working across multiple Linear organizations (e.g., `shllai` and a client/company org `acme`) cannot connect more than one org on a Grid host without overwriting `linear-oauth.json` / `linear-key`.
2. **Per-org rate-limit isolation and automatic org routing**: A single `HostCache` + `RateLimitGovernor` leaks HTTP `429`/cooldown pauses across orgs, and workspace bindings/CLI commands cannot automatically route bare `<slugId>`, `<TEAM-123>`, qualified `<org_slug>:<slug_id>`, or Linear project URLs across connected orgs with fail-closed `teamKey` collision detection.
3. **Daemon HTTP OAuth/API-key routes for Settings UI & remote hosts**: Standalone Grid's Settings → Connections UI (and remote Tailscale HTTPS origins) requires write-only daemon HTTP routes under `/api/linear/auth/*` (`status`, `key`, `oauth/start`, `oauth/callback`, `oauth/complete`, `remove`) rather than loopback-only CLI login.

Porting `1df966f90` directly onto `shllai/grid:main` with standalone Grid identity adaptations delivers full multi-account Linear parity while keeping the diff clean against sibling port `SHL-166` (which touches `doctor.go`, `doctor_test.go`, and `api-and-sockets.md`).

## What Changes

Inspect every source hunk from `/home/ubuntu/code/shllai/hexokit` at commit `1df966f9044a6ebdfb8fbd5cc652a57f0b7a3fa6` (read-only) and port all 43 non-change-metadata files to `shllai/grid:main` with the standalone Grid adaptations and shared-file boundaries below.

### 1. Standalone Grid Module, Path & Identity Adaptations

- **Go module**: All internal imports use `grid/internal/...` (Go module is `grid` in `app/backend/go.mod`, never `hexokit/...`).
- **CLI package path**: Port all `app/backend/cmd/xk/*` files from `1df966f90` to `app/backend/cmd/grid/*`:
  - `doctor.go` (ONLY `linearDoctorCheck()`), `doctor_linear_test.go` (dedicated new test file — see § 6), `plan.go`, `plan_clear.go`, `plan_clear_daemon.go`, `plan_clear_sweep.go`, `plan_policy.go`, `plan_propose.go`, `plan_retry.go`, `plan_test.go`, `plan_tick.go`, `plan_tick_test.go`, `serve.go`.
- **CLI user-facing strings**: Use `grid` in all newly ported/modified CLI help, examples, usage errors, and remediation messages (e.g., `grid plan auth login`, `grid plan auth set -`, `grid plan list --account <org>`, `grid plan bind ...`), never `xk` or `xk-grid`. Preserve existing `app/backend/tests/demo/linear-rationing-oauth.demo` compatibility (the CLI demo runner aliases `xk`/`rk` to the built binary; verify `just test-demo` passes).
- **No dual-channel branches**: `shllai/grid:main` removed `buildid.ChannelGrid` / `buildid.ChannelStable` in `SHL-139` (`5ac15ac76`). Keep standalone Grid's unconditional Grid-native wiring (`useGridPlans()` and `planUseGrid()` already return `true` unconditionally; `apphome.ActiveName()` is always `"grid"`). Do not reintroduce any `ChannelGrid` / `ChannelStable` conditionals or `hexokit-grid` paths.
- **OAuth popup `postMessage` & state home**: State home resolves via `apphome.LinearAccountsPath()` to `${XDG_STATE_HOME:-$HOME/.local/state}/grid/linear-accounts.json` (mode `0600`, dir `0700`). Keep the popup `postMessage` event contract consistent with `1df966f90` (`type: "hexokit:linear-oauth"` or check if any frontend consumer expects a specific string — in `1df966f90` `api/linear_auth.go` emits `{type: "hexokit:linear-oauth", ok: ..., org_slug: ..., error: ...}` so `SHL-166` / frontend OAuth listener matches seamlessly).

### 2. Multi-Account Credential Store (`internal/apphome`, `internal/linear`)

- **`app/backend/internal/apphome/apphome.go` + `apphome_test.go`**:
  - Add `LinearAccountsPath() (string, error)` returning `stateLeaf("linear-accounts.json")` (`$XDG_STATE_HOME/grid/linear-accounts.json`).
  - Add assertion in `apphome_test.go` covering `LinearAccountsPath()`.
- **`app/backend/internal/linear/types.go`, `client.go`, `client_test.go`**:
  - Add `Organization` struct (`ID`, `URLKey`, `Name`) and optional `Organization *Organization` (`json:"organization,omitempty"`) on `Viewer`.
  - Update `Client.Viewer(ctx)` GraphQL query to `query { viewer { id name email organization { id urlKey name } } }`.
  - Add `OrgSlug` (`json:"org_slug,omitempty"`) and `OrgName` (`json:"org_name,omitempty"`) to `ProjectSummary`.
- **`app/backend/internal/linear/accounts.go` + `accounts_test.go`**, **`auth.go`**, **`oauth.go`**:
  - Port `AccountStore`, closed-set `AccountAuthKind` (`oauth` | `api_key`, `ParseAccountAuthKind`), closed-set `AccountSource` (`accounts` | `env` | `legacy_oauth` | `legacy_key`, `ParseAccountSource`), `DefaultAccountsPath()`, `UpsertAccount`, `RemoveAccount`, `ClearAccounts`, `ListAccounts`, `ResolveAccounts`, `AccountOAuthTokenSource`, and `RedactSecrets`.
  - Store format: version `1` JSON at `linear-accounts.json`, mode `0600` (dir `0700`), written atomically via `fsatomic.WriteFile`, guarded by cross-process `filelock.Exclusive` (`linear-accounts.json.lock`) + in-process mutex on every read-modify-write and OAuth token refresh (re-reading disk under lock so concurrent daemon/CLI refreshes never lose rotated refresh tokens or clobber sibling orgs).
  - Full backward compatibility with `LINEAR_API_KEY` env var (surfaced as read-only `env_override: true`, `source: "env"`, `removable: false`), `LINEAR_OAUTH_CLIENT_ID`, legacy `linear-oauth.json` (`legacy_oauth`), and legacy `linear-key` (`legacy_key`).
  - Zero secrets echoed in logs, errors, or HTTP/CLI payloads.

### 3. Per-Account Partitioned `MultiHostCache` & Automatic Routing (`internal/linear`, `internal/validate`, `internal/gridstore`)

- **`app/backend/internal/linear/parse.go` + `parse_test.go`**:
  - Port `ProjectRef{OrgSlug, SlugID}`, `ParseProjectRef(raw)` (Linear project URL `https://linear.app/<orgSlug>/project/...-<slug>`, qualified `<org_slug>:<slug_id>`, and bare `<slug_id>`/UUID), `FormatBindingRef(orgSlug, slugID)`, and backward-compatible `ExtractProjectSlug(raw)`.
- **`app/backend/internal/linear/router.go` + `router_test.go`**:
  - Port `MultiHostCache` (aliased `AccountRouter`): one isolated `*HostCache` + `*RateLimitGovernor` per connected account key (`org_slug`, plus `env`/legacy fallback keys when active) so HTTP `429` or low-budget stretch on one org never pauses/degrades another org.
  - Thread-safe in-memory routing indexes (`slugToOrg`, `teamToOrgs`, `teamsProbed`) rebuilt cleanly on daemon restart (Constitution §II).
  - Concurrent `ListProjectsAll(ctx)` fan-out stamping `OrgSlug`/`OrgName`, degrading gracefully per account on individual errors.
  - Resolution ladder in `ResolveProjectAccount` / `ResolveIssueAccount`:
    1. Explicit `--account` / `?account=` (`ErrAccountNotFound` if disconnected).
    2. Linear project URL `<orgSlug>` or qualified binding `<org_slug>:<slug_id>`.
    3. Cached in-memory `slugToOrg` / `teamToOrgs` (probing all unprobed active accounts via `ListTeams` before accepting a single-org `teamToOrgs` match so colliding team keys never slip past partial indexing).
    4. Single cold-start parallel probe across connected accounts.
    5. Typed `AmbiguousAccountError` (`ErrAmbiguousAccount`) naming colliding `org_slug`s when ≥2 orgs share a `teamKey`.
  - `InvalidateProject`, `InvalidateAccount`, `DropAccount` (scrubs partition + index entries on account removal), `RateLimitStates()`, `CacheFor(orgSlug)`.
- **`app/backend/internal/validate/validate.go` + `validate_test.go`**:
  - Port `ValidateOrgSlug` (`^[a-z0-9][a-z0-9-]{0,62}$`) and `ValidatePlanBindingRef`, delegating `ValidatePlanID` to `ValidatePlanBindingRef` so both bare `<slug_id>` and qualified `<org_slug>:<slug_id>` are accepted and validated strictly.
- **`app/backend/internal/gridstore/plan_links.go` + `plan_links_test.go`**:
  - Port qualified `org_slug:project_slug` persistence and lookup in `SetPlanProject` / `GetPlanProject` / `ListPlanProjects` (backward-compatible with legacy bare slugs; zero SQLite schema change).

### 4. Daemon HTTP Auth Routes & Multi-Account Plan Handlers (`app/backend/api/`)

- **`app/backend/api/linear_auth.go` + `linear_auth_test.go`** and **`app/backend/api/router.go`**:
  - Register all six uniform `GET`/`POST` routes (Constitution §IX):
    - `GET /api/linear/auth/status` — returns `{configured, env_override, oauth_client_id_configured, accounts[]}` with per-account org metadata and live `rate_limit` (`RateLimitState`); zero secrets.
    - `POST /api/linear/auth/key` — 64 KiB cap, validates `{"api_key"}` (or `"key"`) syntactically (`400`) and live via `Viewer` (`401` rejected, `502` upstream error), atomically writes `0600` under discovered `org_slug`, invalidates partition, notifies `plans` SSE, redacts all secret substrings.
    - `POST /api/linear/auth/oauth/start` — resolves `client_id` (body > `LINEAR_OAUTH_CLIENT_ID` > `settings.Load().LinearOAuthClientID`, `400` if empty), stores bounded in-memory PKCE flow (max 64, 10m TTL, single-use), derives `redirect_uri` from validated override or incoming request origin (`X-Forwarded-Proto`/TLS + `r.Host` — supporting Tailscale HTTPS and localhost), returns `{authorize_url, state, redirect_uri, expires_at}` (never `code_verifier`).
    - `GET /api/linear/auth/oauth/callback` — consumes single-use `state` (`400` on missing/unknown/expired), exchanges `code` + `verifier`, discovers org via `Viewer`, persists `0600`, invalidates cache, notifies `plans` SSE, responds `302` to `/?settings=connections` (or `/?settings=connections&linear_error=...`, or self-closing `window.opener.postMessage` HTML when `popup: true`).
    - `POST /api/linear/auth/oauth/complete` — manual-paste completion accepting `{"state", "code"}` or `{"callback_url"}`, executing the identical single-use verification, PKCE exchange, `Viewer` org discovery, `0600` persistence, cache invalidation, and SSE notify.
    - `POST /api/linear/auth/remove` — validates `{"org_slug"}` (`400` invalid, `404` absent, `409` read-only `LINEAR_API_KEY` env override), removes from `linear-accounts.json` under lock, calls `MultiHostCache.DropAccount`, notifies `plans` SSE, returns updated status.
- **`app/backend/api/plans.go`, `plans_view.go`, `plans_watch.go`, `plans_artifacts.go`, `plans_chart.go`, `plans_grid_test.go`**:
  - Wire `AccountStore` + `MultiHostCache` into `Server.plans` (`useMultiAccountLinear`, `linearRouter`, `invalidatePlanCache`, `PlanChanged`).
  - Concurrent `/api/plans` fan-out (optional `?account=<org>`) tagging `org_slug`/`org_name` on rows and `/api/plans/{id}` project views, deduplicating mixed bare/qualified bindings while merging `workspaces`.
  - `/api/plans/{id}/bind` persists qualified `org_slug:project_slug` when org is known and returns `org_slug`.
  - `planWatcher.probePlans` groups bound plan refs by resolved account and invokes `HostCache.ProbeBatch` per org partition.
  - Return HTTP `409 Conflict` on `linear.ErrAmbiguousAccount`.

### 5. CLI & Daemon Wiring (`app/backend/cmd/grid/`)

- **`plan.go`, `plan_clear.go`, `plan_clear_daemon.go`, `plan_clear_sweep.go`, `plan_policy.go`, `plan_propose.go`, `plan_retry.go`, `plan_tick.go`, `serve.go`** + **`plan_test.go`, `plan_tick_test.go`**:
  - Multi-account `grid plan auth status|login|set|clear` with `--account <org>` filtering/targeting (preserving offline `grid plan auth set <key>` when called bare without `--account` or `--verify`).
  - `grid plan list [--account <org>] [--json]` concurrent fan-out with `org_slug`/`org_name` and org column when multiple orgs are connected.
  - Optional `--account <org>` routing flag across `grid plan` subcommands (`show`, `frontier`, `tick`, `bind`, `init`, `inbox`, `answer`, `reject`, `clear`, `result`, `issue`, `propose`, `retry`, `policy`, `map`, `chart`).
  - `serve.go` wires `daemonPlanRouterFn` to `srv.LinearRouter()` so daemon background plan ticks and `batchProbeBoundPlans` share the daemon's partitioned `MultiHostCache`.
- **`doctor.go` + `doctor_linear_test.go`**:
  - Update ONLY `linearDoctorCheck()` in `doctor.go` to summarize multi-account connected orgs (plus env/legacy fallback) with `grid plan auth login` / `grid plan auth set -` remediation copy and zero secret printing.
  - Place `TestLinearDoctorCheck_MultiAccountSummary` (and any new linear doctor tests) in dedicated `app/backend/cmd/grid/doctor_linear_test.go`.

### 6. Shared-Edit Coordination with Sibling Port (`SHL-166`)

To avoid merge conflicts and never overwrite sibling hunks owned by `SHL-166` (SHL-129 UI/qualification port):

1. **`app/backend/cmd/grid/doctor.go`**: Edit ONLY `linearDoctorCheck()` (currently lines ~251–279). Do NOT alter `gmuxdCheck()`, `tmux` check ordering, or any other doctor check.
2. **`app/backend/cmd/grid/doctor_test.go`**: Do NOT modify `doctor_test.go`. Place `TestLinearDoctorCheck_MultiAccountSummary` in a dedicated `app/backend/cmd/grid/doctor_linear_test.go`.
3. **`docs/memory/hexokit/api-and-sockets.md`**: Edit ONLY the frontmatter `description` (line 3), `/api/plans*` rows, and the six new `/api/linear/auth/*` rows. Do NOT alter `/api/health` or the `gmux`/`tmux` health capability section owned by `SHL-166`.
4. **Pre-merge rebase**: Fetch and rebase onto latest `origin/main` before merging so any merged edits from `SHL-166` (or `SHL-140`) in shared files coexist cleanly.

## Affected Memory

Keep the current `docs/memory/hexokit/` directory path in `shllai/grid`:

- `hexokit/plan-machine`: (modify) Document multi-account `linear-accounts.json` credential store (`$XDG_STATE_HOME/grid/linear-accounts.json`), `Viewer` org discovery, per-account partitioned `MultiHostCache` + `RateLimitGovernor`, automatic URL/binding/index/probe routing ladder, qualified `org_slug:project_slug` bindings, `grid plan auth`/`list` multi-account CLI, `teamKey` collision rules, and the three design decisions from `1df966f90`.
- `hexokit/api-and-sockets`: (modify) Update ONLY frontmatter `description` (line 3), `/api/plans*` rows (additive `org_slug`/`org_name`, `?account=`, qualified binding), and add the six `/api/linear/auth/*` route rows. Leave `/api/health` and `gmux`/`tmux` health sections untouched for `SHL-166`.
- `hexokit/configuration`: (modify) Add `LinearAccountsPath` (`linear-accounts.json`) to the `internal/apphome` state-home leaf resolver inventory.
- `hexokit/index`: (modify) Update index rows via `fab docs-index` (or match updated frontmatter descriptions of `api-and-sockets.md` and `plan-machine.md`).

## Impact

- **Backend packages touched**:
  - `app/backend/internal/apphome/` (`apphome.go`, `apphome_test.go`)
  - `app/backend/internal/linear/` (`accounts.go`, `accounts_test.go`, `auth.go`, `client.go`, `client_test.go`, `oauth.go`, `parse.go`, `parse_test.go`, `router.go`, `router_test.go`, `types.go`)
  - `app/backend/internal/validate/` (`validate.go`, `validate_test.go`)
  - `app/backend/internal/gridstore/` (`plan_links.go`, `plan_links_test.go`)
  - `app/backend/api/` (`linear_auth.go`, `linear_auth_test.go`, `plans.go`, `plans_artifacts.go`, `plans_chart.go`, `plans_grid_test.go`, `plans_view.go`, `plans_watch.go`, `router.go`)
  - `app/backend/cmd/grid/` (`doctor.go` [only `linearDoctorCheck()`], `doctor_linear_test.go` [new], `plan.go`, `plan_clear.go`, `plan_clear_daemon.go`, `plan_clear_sweep.go`, `plan_policy.go`, `plan_propose.go`, `plan_retry.go`, `plan_test.go`, `plan_tick.go`, `plan_tick_test.go`, `serve.go`)
- **Documentation touched**:
  - `docs/memory/hexokit/{api-and-sockets,configuration,index,plan-machine}.md`
- **Verification & Acceptance**:
  - `just lint` (0 issues)
  - `go test -race` on `./api/...`, `./cmd/grid/...`, `./internal/apphome/...`, `./internal/gridstore/...`, `./internal/linear/...`, `./internal/validate/...` (mock Linear GraphQL/OAuth servers only; zero live Linear calls)
  - `just test-backend` and `just test-demo` pass
  - Single scoped PR targeting `shllai/grid:main` referencing `SHL-165` (`(SHL-165)` in title, `Closes SHL-165` in body)
  - Concise `## Result` recorded via `xk plan result SHL-165 -` before finishing

## Open Questions

- None blocking — source commit `1df966f9044a6ebdfb8fbd5cc652a57f0b7a3fa6`, standalone Grid path/identity rules, sibling `SHL-166` file-boundary constraints, and acceptance checks are all explicitly specified in the `SHL-165` brief.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Port all 43 non-change-metadata files from `/home/ubuntu/code/shllai/hexokit` commit `1df966f9044a6ebdfb8fbd5cc652a57f0b7a3fa6` (read-only) onto `shllai/grid:main` using Go module `grid` and `app/backend/cmd/grid/*` with zero `ChannelGrid`/`ChannelStable` branches | Explicitly mandated by SHL-165 Issue Brief § Source Reference and § Scope #1 | S:95 R:90 A:95 D:95 |
| 2 | Certain | Store multi-account credentials at `apphome.LinearAccountsPath()` (`$XDG_STATE_HOME/grid/linear-accounts.json`), mode `0600`, atomic `fsatomic.WriteFile`, cross-process `filelock.Exclusive` (`linear-accounts.json.lock`), preserving backward compatibility with `LINEAR_API_KEY`, `LINEAR_OAUTH_CLIENT_ID`, `linear-oauth.json`, and `linear-key` | Explicit in SHL-165 § Scope #1 and Constitution §II | S:95 R:85 A:95 D:95 |
| 3 | Certain | Enforce strict shared-edit boundaries with sibling `SHL-166`: edit only `linearDoctorCheck()` in `doctor.go`, place `TestLinearDoctorCheck_MultiAccountSummary` in dedicated `app/backend/cmd/grid/doctor_linear_test.go` (do not edit `doctor_test.go`), and edit only frontmatter line 3 + `/api/plans*` + `/api/linear/auth/*` rows in `docs/memory/hexokit/api-and-sockets.md` | Explicitly mandated by SHL-165 § Shared-Edit Coordination with Sibling Port (SHL-166) | S:95 R:95 A:95 D:95 |
| 4 | Certain | Target base branch `main` on `shllai/grid` (`fab status set-base-branch <change> main`) and never modify `/home/ubuntu/code/shllai/hexokit` or its worktrees | Explicitly mandated by Plan Cutover Notice, Policy, and Completion & Handoff Rule | S:95 R:95 A:95 D:95 |
| 5 | Confident | Preserve the `postMessage` payload type `"hexokit:linear-oauth"` in `api/linear_auth.go` popup OAuth callback HTML so the sibling `SHL-166` frontend OAuth listener matches without cross-PR breakage | `1df966f90` emits `type: "hexokit:linear-oauth"` and `SHL-166` ports the corresponding frontend `SHL-129` Settings → Connections UI verbatim; keeping the wire message type identical avoids an uncoordinated cross-PR mismatch | S:75 R:85 A:80 D:75 |
| 6 | Certain | Keep `grid plan auth set <key>` offline-compatible when invoked bare (no `--account` and no `--verify`) so existing offline CLI demo `linear-rationing-oauth.demo` continues passing without live network calls, while `--verify` / `--account <org>` and `POST /api/linear/auth/key` persist to `linear-accounts.json` | Matches `1df966f90` behavior and ensures `just test-demo` passes with zero live Linear calls per Acceptance criteria | S:80 R:85 A:90 D:80 |
| 7 | Certain | Use `grid` CLI binary name in newly ported/modified help, remediation, and doctor strings (`grid plan auth login`, `grid plan auth set -`, `grid plan list --account <org>`) rather than `xk` or `xk-grid` | Explicitly specified in SHL-165 § Scope #1 | S:90 R:95 A:90 D:90 |

7 assumptions (6 certain, 1 confident, 0 tentative, 0 unresolved).
