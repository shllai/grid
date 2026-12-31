# Plan: Port HexoKit Linear OAuth, Plan Label Picker, Host Selector & Link Fixes

**Change**: 261230-quet-linear-oauth-plan-picker-host-links
**Intake**: `intake.md`

## Requirements

### Linear Auth: Public PKCE OAuth App, Universal `shll.ai` Callback & Env Auth Removal

#### R1: Default Public PKCE Linear OAuth App & Redirect URI Validation
`app/backend/internal/linear/` SHALL provide compiled-in public PKCE defaults (`DefaultOAuthClientID = "d589592c7c30a8d3e8712eee9bd6f70b"`, `DefaultOAuthRedirectURI = "https://shll.ai/oauth/linear/callback/"`, `EnvOAuthRedirectURI = "LINEAR_OAUTH_REDIRECT_URI"`), a shared `ValidateOAuthRedirectURI` validator accepting `https://` or loopback `http://` (`127.0.0.1`, `localhost`, `::1`) without userinfo/query/fragment/whitespace/control chars (max 512 bytes), a shared `ParseOAuthCallbackInput` parser handling full pasted callback URLs (`?code=&state=` or `?error=`) and raw authorization codes, and manual stdin-paste OAuth login (`RunOAuthPKCEManualLogin`) while preserving loopback listener mode for explicit loopback redirects or `--port > 0`.

- **GIVEN** no custom `linear.oauth_client_id` or `linear.oauth_redirect_uri` is configured
- **WHEN** a user starts Linear OAuth from Settings or `grid plan auth login`
- **THEN** Grid resolves `d589592c7c30a8d3e8712eee9bd6f70b` and `https://shll.ai/oauth/linear/callback/` without requiring admin setup or local port binding
- **AND** pasting the callback URL from `shll.ai` validates `state`, exchanges PKCE, discovers org via `Viewer`, and persists credentials into `linear-accounts.json` (`0600`)

#### R2: Settings Registry Key & Daemon Auth Status/Start/Complete Routes
`app/backend/internal/settings/` SHALL register `linear.oauth_redirect_uri` (string, default `""`, category `"connectivity"`, `ui: false`, `live: true`, validated with `ValidateOAuthRedirectURI`). `app/backend/api/linear_auth.go` SHALL resolve `client_id` (`body` > `LINEAR_OAUTH_CLIENT_ID` > settings/provider > `DefaultOAuthClientID`) and `redirect_uri` (`body` > `LINEAR_OAUTH_REDIRECT_URI` > settings/provider > `DefaultOAuthRedirectURI`), and `GET /api/linear/auth/status` SHALL emit additive non-secret metadata `using_default_oauth_app` and `oauth_redirect_uri` alongside `oauth_client_id_configured` and `accounts`.

- **GIVEN** a fresh Grid daemon with default settings
- **WHEN** a client requests `GET /api/linear/auth/status`
- **THEN** the response reports `oauth_client_id_configured: true`, `using_default_oauth_app: true`, and `oauth_redirect_uri: "https://shll.ai/oauth/linear/callback/"`
- **AND** overriding `linear.oauth_client_id` or `linear.oauth_redirect_uri` via Settings or env updates the resolved values live without restarting the daemon

#### R3: Remove `LINEAR_API_KEY` Environment Variable Auth Path
Grid SHALL NOT read `LINEAR_API_KEY` from the process environment as a Linear Plan Machine credential source. `EnvAPIKey`, `AuthSourceEnv`, `AccountSourceEnv`, `EnvAccountSlug`, `ErrAccountReadOnly`, `env_override`, and the unused `envOverride` return values on `AccountStore.ListAccounts`/`ResolveAccounts` MUST be removed across `internal/linear`, `api/linear_auth.go`, `cmd/grid/plan.go`, `cmd/grid/doctor.go`, `app/frontend/src/api/client.ts`, and `settings-linear-auth.tsx`. Unrelated third-party MCP server examples (`settings-agent-mcp.tsx`, `gig_mcp_test.go`, `gigfacts/mcp_test.go`, `client.test.ts`) MUST remain untouched.

- **GIVEN** `LINEAR_API_KEY=lin_api_env_key` is exported in the process environment and no credentials are saved in `$XDG_STATE_HOME/grid/`
- **WHEN** `GET /api/linear/auth/status`, `grid plan auth status`, `grid doctor`, or `linear.ResolveCredential` runs
- **THEN** Linear authentication is reported as not configured (`configured: false`, no `env` account, no `env_override` field)
- **AND** stored OAuth and Personal API key accounts in `linear-accounts.json` / `linear-key` continue working normally

#### R4: Zero-Config Settings OAuth UI & Connected Accounts Parity
`app/frontend/src/components/settings-linear-auth.tsx` and `app/frontend/src/api/client.ts` SHALL expose a 1-click **Connect with Linear (OAuth)** button that works with zero configuration, opens Linear in a new tab, and immediately opens and auto-focuses the 2-step `shll.ai` copy-paste callback panel; SHALL move `linear.oauth_client_id` and `linear.oauth_redirect_uri` into a collapsed **Custom OAuth app** disclosure (`linear-oauth-custom-toggle`); SHALL keep the collapsed write-only **Add Personal API Key** flow, connected accounts list, rate-limit headroom, reconnect/disconnect actions, and multi-org workspace badges intact; and SHALL remove all `"env"` / `LINEAR_API_KEY` UI branches.

- **GIVEN** Settings → Hosts → Connections is opened with default configuration
- **WHEN** the user clicks **Connect with Linear (OAuth)**
- **THEN** `startLinearOAuth()` is called without prompting for a Client ID, Linear opens in a new tab, and the 2-step copy-paste callback input is shown and focused immediately
- **AND** submitting a valid pasted callback URL connects the workspace and updates the account list and multi-org badges

### Plan Discovery: `plan` Project Label Filter & Link Plan Picker

#### R5: Linear Project Label Client, Schema & Partitioned Cache
`app/backend/internal/linear/` SHALL define `PlanProjectLabel = "plan"` and `PlanProjectLabelColor = "#22c55e"`, extend `ProjectSummary` with `Labels []string` and case-insensitive `HasLabel(name)`, select project labels in `ListProjects`, add server-side GraphQL `ListProjectsByLabel`, add `ListProjectLabels`/`EnsureProjectLabel`/`AddProjectLabel`/`RemoveProjectLabel` preserving all existing project labels on update, ensure the `"plan"` project label in `EnsurePlanSchema`, and expose `LabeledProjectFetcher` + `HostCache.ListProjectsByLabel` + `MultiHostCache.ListProjectsByLabelAll` with 30s TTL caching, singleflight deduplication, stale-while-error fallback, and fallback filtering for test stubs.

- **GIVEN** a Linear organization containing 50 projects where only 3 carry the `plan` project label
- **WHEN** `ListProjectsByLabel(ctx, "plan")` is called
- **THEN** Linear's server-side GraphQL filter returns only those 3 labeled projects sorted by `UpdatedAt` descending
- **AND** calling `AddProjectLabel` or `RemoveProjectLabel` modifies only the `plan` label ID while preserving all other labels on the project

#### R6: Backend Plan Filtering, Discovery, Link & Unlink Endpoints
`app/backend/api/` SHALL filter `GET /api/plans?include_unbound=1` to locally bound plans (always included even if unlabeled) plus non-terminal unbound projects carrying the `plan` label without calling `GetProjectGraph` on unlabeled projects; SHALL add `GET /api/plans/discover` (optional `?account=&q=`, zero `GetProjectGraph` calls, joining `planBindings` and returning `{ configured, projects }`); SHALL add `POST /api/plans/{id}/link` and `POST /api/plans/{id}/unlink` (uniform `POST`, per-project locked, cache invalidation + `event: plans` broadcast); and SHALL best-effort attach the `plan` label on `POST /api/plans/{id}/bind`.

- **GIVEN** two connected Linear orgs with 1 locally bound unlabeled project, 2 unbound `plan`-labeled projects, and 10 unlabeled projects
- **WHEN** a client calls `GET /api/plans?include_unbound=1`
- **THEN** only the 1 bound project and 2 `plan`-labeled projects are returned and `GetProjectGraph` is never invoked for the 10 unlabeled projects
- **AND** calling `GET /api/plans/discover` lists all 13 non-terminal projects with accurate `linked` and `bound_workspaces` metadata using zero `GetProjectGraph` calls

#### R7: Link Plan Picker UI, Sidebar Controls & Command Palette
`app/frontend/src/` SHALL add `discoverPlans`, `linkPlan`, and `unlinkPlan` in `src/api/client.ts`; mount `LinkPlanDialog` via `PlanProvider` (`contexts/plan-context.tsx`) with search + org filtering and `Linked`/`Bound` badges that attach the `plan` label and refresh the sidebar without navigating away; add a `+` Link Plan header button, a `No linked plans` empty-state link button, and an `Unlink plan` action on unbound plan flyout cards in `PlansSection` (`components/sidebar/plans-section.tsx`, mounted in `GridSidebar` via `GridSidebarPlans`); and register `Plan: Link Linear project…` in the `Cmd+K` command palette (`lib/palette/plan.ts`, `hooks/use-global-palette-actions.ts`).

- **GIVEN** the user opens the Link Plan picker from the sidebar `+` button, empty state, or `Cmd+K`
- **WHEN** the user selects an unlinked project in `LinkPlanDialog`
- **THEN** `POST /api/plans/{id}/link` is called, the sidebar `PLANS` list updates via live refresh, and the app stays on the current route
- **AND** clicking **Unlink plan** on an unbound plan's flyout card calls `POST /api/plans/{id}/unlink` and removes it from the sidebar

### Plan Placement: Whole-Plan Execution Host Selector

#### R8: Backend Execution Host View & Host Switching Endpoint
`app/backend/api/plans_execution_host.go`, `plans.go`, `plans_view.go`, and `router.go` SHALL attach `execution_host` (`current`, `owner_host`, `local_host`, `is_local`, `active_workers`, `local_active_attempts`, `hosts`) to `GET /api/plans/{id}` (defaulting to local host when `owner_host` is unset) and register `POST /api/plans/{id}/execution-host` (`{ host, workspace? }`). Switching SHALL execute under the shared `"content:" + slug` lock, fetch a fresh `GetProjectGraph`, refuse with `409 Conflict` when workers are active (Linear frontier `Running` + local/peer active attempts), verify remote destination `/api/health` (`502` on unavailable) and preparedness (Linear auth, plan access, and eligible workspace without hijacking workspaces bound to other plans → `409`), probe remote peer workspaces via `GET <peer>/api/grid/host` first (extracting non-protected `workspaces[].slug`) with fallback to `GET <peer>/api/servers` on `404`/`503`, send `X-Grid-Api-Version: 1` on mutating peer `POST` calls, delegate remote binding to `POST <peer>/api/plans/{ref}/bind` (`takeover: true`), roll back `owner_host` in `bindPlanLocked` if local binding fails, and invalidate/broadcast caches cleanly.

- **GIVEN** two configured Grid hosts (`mac-mini` local and `aws-01` remote) sharing a Linear plan with zero active workers
- **WHEN** a client calls `POST /api/plans/{id}/execution-host` with `{ "host": "aws-01" }`
- **THEN** Grid probes `aws-01` health, plan accessibility, and `/api/grid/host` workspaces, binds the plan on `aws-01` (`takeover: true`), updates `owner_host` in Linear `## Policy`, and returns the updated `execution_host` view with `current: "aws-01"`
- **AND** if any worker is active or `aws-01` has no free user workspace, Grid returns `409 Conflict` and leaves existing bindings and `owner_host` untouched

#### R9: Plan Page Execution Host Selector UI
`app/frontend/src/api/client.ts`, `components/plan/plan-page.tsx`, `components/plan/mobile-plan-view.tsx`, and `components/plan/plan-map-drawer.tsx` SHALL render an **Execution host** `<select>` on desktop and mobile plan headers bound to `execution_host.current`, disable it with an explanation when `active_workers.length > 0`, revert selection and show a `role="alert"` error banner on switch failure, and display `owner_host` in `PlanMapDrawer` under `## Policy (Live)`.

- **GIVEN** a plan detail page is opened on desktop or mobile
- **WHEN** `active_workers` is empty and the user selects another host from the **Execution host** selector
- **THEN** `POST /api/plans/{id}/execution-host` is invoked and the header reflects the new host
- **AND** if `active_workers` is non-empty, the selector is disabled with an explanation; if the switch fails, the selection reverts and an accessible `role="alert"` banner shows the error

### Terminal Links: Open Plan Links in Main App

#### R10: Plan Link Classification & In-App Navigation Across Grid & Operator Terminals
`app/frontend/src/lib/plan-address.ts` SHALL export `isValidPlanId` and `planRoutePath` (preserving supported query params `?plan=queue`, `?settings=...` and `#hash` fragments). `app/frontend/src/lib/terminal-links.ts` SHALL classify recognized `/plan/$id` links as `kind: "plan"` before canonical tab, loopback proxy, and external/WebView fallbacks across canonical host URLs, current origins, same-port loopback aliases (`127.0.0.1`/`localhost`/`[::1]`), and Desktop Shell hosts (`current`/`active` and remote hosts). `TerminalLinkCard` and `TerminalLinkBar` SHALL render a `plan` chip and **Open plan** primary action while keeping **Open** (external) and **Copy**. Both `<GridTerminal>` (`grid-terminal-surface.tsx`, `grid-terminal.tsx` with `useShellTerminalLinkHosts()`) and `TerminalClient`/`AppShell` (`app.tsx`) SHALL navigate the main app directly to `/plan/$id` on plain clicks without creating/selecting/replacing any WebView surface, route remote shell plan links through the shell host bridge, and preserve Back navigation to the terminal.

- **GIVEN** a `/plan/<slugId>` bare URL or OSC 8 hyperlink printed in `<GridTerminal>` or `TerminalClient` (even when a WebView surface is open beside it)
- **WHEN** the user hovers or clicks the link
- **THEN** the hover card / mobile bar shows the `plan` chip with **Open plan** as primary action, and clicking navigates the main app directly to `/plan/<slugId>` (preserving `?plan=queue`/`#hash`) without opening or altering any WebView
- **AND** browser Back restores the original terminal intact

### CLI, Specs & Verification

#### R11: Grid CLI Subcommands, Help Text & Spec Updates
`app/backend/cmd/grid/plan.go` SHALL update `grid plan auth login` (default `shll.ai` copy-paste with SSH browser suppression and `--port`/loopback opt-in), `grid plan list` (default bound + `plan`-labeled with `--all` override and `linked` field), and add daemon-first `grid plan link` and `grid plan unlink` subcommands. Cobra help strings in `cmd/grid/plan.go`, `app/backend/cmd/grid/skill/plan.md`, `docs/site/skill/plan.md`, `docs/specs/api.md`, and `docs/specs/plan-to-plan/spec-plan-machine.md` SHALL be updated to remove `LINEAR_API_KEY` guidance and document Grid's OAuth/Personal API key connection flow, `plan` label selection + `link`/`unlink`, and host selection boundary.

- **GIVEN** a user inspects `grid plan --help`, `grid plan auth --help`, `grid plan list --help`, `grid skill plan`, `docs/specs/api.md`, or `docs/specs/plan-to-plan/spec-plan-machine.md`
- **WHEN** they follow the documented setup and plan selection commands
- **THEN** all guidance reflects `grid` CLI commands, zero-config Linear OAuth / Personal API key storage (no `LINEAR_API_KEY`), `plan` label discovery (`--all`, `link`/`unlink`), and plan host selection

#### R12: Comprehensive Unit, Integration, Playwright E2E & Demo Verification
Backend Go tests (`-race`), Frontend Vitest unit tests, Playwright E2E specs (`linear-auth.spec.ts`, `plans-link-filter.spec.ts`, `terminal-links.spec.ts`), and `just demo` specs (CLI + web) SHALL verify OAuth connect flow + `LINEAR_API_KEY` removal, `plan` label discovery + Link Plan picker, execution host selector, and terminal plan link opening in Grid.

- **GIVEN** the full implementation is complete
- **WHEN** backend `-race` tests, frontend type-check/unit tests, Playwright E2E specs, and CLI verification run via `just` recipes
- **THEN** all tests pass on the isolated throwaway rig with zero regressions

### Non-Goals

- **Local Grid plan execution runtime** — `SHL-153` owns local plan execution on Grid's substrate; this change scopes the selector strictly to choosing the plan's execution host (`owner_host` + workspace binding).
- **MCP server example env vars** — `LINEAR_API_KEY` appearing as a sample third-party MCP server environment variable in `settings-agent-mcp.tsx`, `gig_mcp_test.go`, `gigfacts/mcp_test.go`, and `client.test.ts` is unrelated to Grid's Linear Plan Machine auth and is out of scope.

### Design Decisions

#### Remote Peer Workspace Discovery Prefers `/api/grid/host` with `/api/servers` Fallback
**Decision**: In `POST /api/plans/{id}/execution-host`, probe remote peer workspaces via `GET <peer>/api/grid/host` (non-protected `workspaces[].slug`) first, falling back to `GET <peer>/api/servers` (`[{ name }]`) only on `404`/`503`, and send `X-Grid-Api-Version: 1` on mutating peer `POST` calls.
**Why**: Grid stores workspaces in SQLite (`state.db`, served by `/api/grid/host`), not tmux (`/api/servers` returns tmux sockets), and `apiVersionGuardMiddleware` governs mutating `/api/*` writes; falling back to `/api/servers` preserves interoperability with legacy HexoKit peers.
**Rejected**: Calling only `/api/servers` (would see zero workspaces on a pure-Grid peer with no tmux servers) or removing `/api/servers` fallback (would break mixed Grid ↔ HexoKit multi-host fleets).
*Introduced by*: 261230-quet-linear-oauth-plan-picker-host-links

#### Universal Public PKCE OAuth App with `shll.ai` Copy-Paste Callback
**Decision**: Ship the shared public PKCE client ID (`d589592c7c30a8d3e8712eee9bd6f70b`) and `https://shll.ai/oauth/linear/callback/` as Grid's default OAuth configuration while retaining `linear.oauth_client_id` / `linear.oauth_redirect_uri` overrides and loopback opt-in.
**Why**: Enables non-owner Linear members on local and remote Tailscale/VM hosts to connect out of the box without per-VM Callback URL registration or SSH tunnels, reusing the same `shll.ai` callback infrastructure as HexoKit.
**Rejected**: Auto-redirecting from `shll.ai` to an encoded origin in `state` (open-redirect / code-theft vector) or keeping empty defaults (locks out non-owner members and remote hosts).
*Introduced by*: 261230-quet-linear-oauth-plan-picker-host-links

### Deprecated Requirements

#### `LINEAR_API_KEY` Environment Variable Auth Path
**Reason**: Hidden environment overrides created non-removable read-only synthetic `env` accounts that diverged between interactive shells and supervised `gridd` daemons and complicated multi-org routing.
**Migration**: Users authenticate via Settings → Hosts → Connections (**Connect with Linear (OAuth)** or **Add Personal API Key**) or CLI (`grid plan auth login` / `grid plan auth set -`).

## Tasks

### Phase 1: Linear Auth — Public PKCE Defaults & Remove `LINEAR_API_KEY` Env Path

- [x] T001 Implement public PKCE defaults (`DefaultOAuthClientID`, `DefaultOAuthRedirectURI`, `EnvOAuthRedirectURI`), `ValidateOAuthRedirectURI`, `ParseOAuthCallbackInput`, and `RunOAuthPKCEManualLogin`, and remove `EnvAPIKey`/`AuthSourceEnv`/`AccountSourceEnv`/`EnvAccountSlug`/`ErrAccountReadOnly`/`envOverride` across `app/backend/internal/linear/oauth.go`, `auth.go`, `accounts.go`, `router.go`, `app/backend/internal/apphome/apphome.go`, and their unit tests (`oauth_test.go`, `auth_test.go`, `accounts_test.go`, `router_test.go`) <!-- R1, R3 -->
- [x] T002 Register `linear.oauth_redirect_uri` in `app/backend/internal/settings/settings.go` (and update `linear.oauth_client_id` description + tests in `settings_test.go`, `registry_test.go`, `app/backend/api/settings_test.go`) and update `app/backend/api/linear_auth.go` (+ `linear_auth_test.go`) with default client ID / redirect URI resolution, additive `using_default_oauth_app`/`oauth_redirect_uri` status fields, and removal of `env_override`/`ErrAccountReadOnly` <!-- R2, R3 -->

### Phase 2: Plan Label Filtering, Discovery & Execution Host Selector (Backend)

- [x] T003 Implement `PlanProjectLabel = "plan"` (`#22c55e`), `ProjectSummary.Labels`/`HasLabel`, `ListProjects` labels selection, `ListProjectsByLabel`, `ListProjectLabels`/`EnsureProjectLabel`/`AddProjectLabel`/`RemoveProjectLabel`, `EnsurePlanSchema` `"project:plan"` provisioning, and `LabeledProjectFetcher` / `HostCache.ListProjectsByLabel` / `MultiHostCache.ListProjectsByLabelAll` in `app/backend/internal/linear/types.go`, `client.go`, `cache.go`, `router.go`, and tests (`client_test.go`, `cache_test.go`, `router_test.go`) <!-- R5 -->
- [x] T004 Filter `GET /api/plans?include_unbound=1` via `ListProjectsByLabel`/`ListProjectsByLabelAll`, add `GET /api/plans/discover`, `POST /api/plans/{id}/link`, and `POST /api/plans/{id}/unlink`, and best-effort auto-label on `POST /api/plans/{id}/bind` in `app/backend/api/plans.go`, `plans_view.go`, `router.go`, and tests (`plans_test.go`, `plans_fake_test.go`, `linear_auth_test.go`) <!-- R6 -->
- [x] T005 Implement whole-plan execution host view (`GET /api/plans/{id}` `execution_host`) and switching (`POST /api/plans/{id}/execution-host`) with active-worker fencing, `bindPlanLocked` rollback on bind failure, remote peer `/api/grid/host` (with `/api/servers` fallback) workspace discovery, and `X-Grid-Api-Version: 1` peer mutations in `app/backend/api/plans_execution_host.go`, `plans.go`, `plans_view.go`, `router.go`, and tests (`plans_execution_host_test.go`, `plans_fake_test.go`) <!-- R8 -->

### Phase 3: Grid CLI, Doctor, Specs & Skill Docs

- [x] T006 Update `app/backend/cmd/grid/plan.go`, `app/backend/cmd/grid/doctor.go`, and CLI tests (`plan_test.go`, `plan_clear_test.go`, `plan_propose_test.go`, `plan_tick_test.go`, `plan_grid_test.go`, `doctor_test.go`, `doctor_linear_test.go`) for default `shll.ai` copy-paste `grid plan auth login` (SSH browser suppression + `--port`/loopback opt-in), `LINEAR_API_KEY` env removal, `grid plan list [--all]`, and daemon-first `grid plan link` / `grid plan unlink` <!-- R1, R3, R11 -->
- [x] T007 [P] Update Linear connection, `plan` label selection, and plan host selector guidance in `docs/specs/api.md`, `docs/specs/plan-to-plan/spec-plan-machine.md`, `app/backend/cmd/grid/skill/plan.md`, and `docs/site/skill/plan.md` <!-- R11 -->

### Phase 4: Frontend — OAuth UI, Link Plan Picker, Execution Host Selector & Terminal Plan Links

- [x] T008 Update `app/frontend/src/api/client.ts` (+ `client.plans.test.ts`) and `app/frontend/src/components/settings-linear-auth.tsx` (+ `settings-linear-auth.test.tsx`, `settings-dialog.test.tsx`, `settings-remote-panel.test.tsx`, `plan-page.test.tsx`) for zero-config public PKCE OAuth connect + 2-step `shll.ai` paste panel, collapsed Custom OAuth app disclosure (`linear.oauth_client_id` + `linear.oauth_redirect_uri`), removal of `env`/`env_override`/`LINEAR_API_KEY` UI branches, and verified multi-org badge parity <!-- R4, R3 -->
- [x] T009 [P] Implement `LinkPlanDialog` (`app/frontend/src/components/plan/link-plan-dialog.tsx` + `link-plan-dialog.test.tsx`), wire it into `PlanProvider` (`app/frontend/src/contexts/plan-context.tsx`), add `+` Link Plan header button, `No linked plans` empty-state button, and unbound flyout `Unlink plan` action in `app/frontend/src/components/sidebar/plans-section.tsx` (+ `plans-section.test.tsx`), and register `Plan: Link Linear project…` in `app/frontend/src/lib/palette/plan.ts` (+ `plan.test.ts`) and `app/frontend/src/hooks/use-global-palette-actions.ts` <!-- R7 -->
- [x] T010 [P] Add **Execution host** `<select>` (with active-worker disable explanation and failure revert + `role="alert"` banner) to `app/frontend/src/components/plan/plan-page.tsx` and `app/frontend/src/components/plan/mobile-plan-view.tsx`, and surface `owner_host` in `app/frontend/src/components/plan/plan-map-drawer.tsx` (updating `plan-page.test.tsx`) <!-- R9 -->
- [x] T011 [P] Export `isValidPlanId`/`planRoutePath` from `app/frontend/src/lib/plan-address.ts`, classify `/plan/$id` links as `kind: "plan"` in `app/frontend/src/lib/terminal-links.ts` (+ `terminal-links.test.ts`), update `TerminalLinkCard` and `TerminalLinkBar` (+ tests) with `plan` chip and **Open plan** primary action, and handle `kind: "plan"` in `app/frontend/src/components/grid/surfaces/grid-terminal-surface.tsx`, `app/frontend/src/components/grid-terminal/grid-terminal.tsx`, and `app/frontend/src/app.tsx` (with `useShellTerminalLinkHosts()` + unit tests in `app.test.tsx`, `terminal-client.test.tsx`, and Grid terminal surface tests) <!-- R10 -->

### Phase 5: End-to-End Verification, Demos & Qualification

- [x] T012 Add/update Playwright E2E specs (`app/frontend/tests/e2e/linear-auth.spec.ts`, `_linear-auth-mock.ts`, `plans-link-filter.spec.ts`, `terminal-links.spec.ts`) with Test Intent Comments and demo specs (`app/frontend/tests/demo/linear-auth.demo.ts`, `plan-label-link.demo.ts`, `app/backend/tests/demo/plan-label-link.demo`, `plan-label-link-linear.py`, `remove-linear-api-key-env.demo`), then run backend (`just test-backend-race`, `just lint`), frontend (`just check`, `just test-frontend`), and targeted E2E (`just test-e2e`) verification <!-- R12 -->

## Execution Order

- T001 blocks T002, T003, and T006
- T003 blocks T004
- T004 blocks T005 and T006
- T002, T004, T005 complete backend contracts before T008–T010 and T012
- T007, T009, T010, and T011 can proceed in parallel once API client shapes are clear
- T012 runs after all implementation tasks T001–T011 are complete

## Acceptance

### Functional Completeness

- [x] A-001 R1: `DefaultOAuthClientID` (`d589592c7c30a8d3e8712eee9bd6f70b`), `DefaultOAuthRedirectURI` (`https://shll.ai/oauth/linear/callback/`), `ValidateOAuthRedirectURI`, `ParseOAuthCallbackInput`, and `RunOAuthPKCEManualLogin` exist in `internal/linear` and pass unit tests — verified in `app/backend/internal/linear/oauth.go`, `auth.go`, and `just test-backend-race ./internal/linear/...`
- [x] A-002 R2: `linear.oauth_redirect_uri` is registered and validated in `internal/settings`, and `GET /api/linear/auth/status` returns `oauth_client_id_configured`, `using_default_oauth_app`, and `oauth_redirect_uri` — verified in `settings.go`, `api/linear_auth.go`, and `-race` tests
- [x] A-003 R4: Settings → Hosts → Connections connects with Linear via zero-config OAuth + 2-step `shll.ai` paste panel, collapses custom OAuth settings under `linear-oauth-custom-toggle`, preserves Personal API key / connected accounts / multi-org badges — verified in `settings-linear-auth.tsx`, Vitest, and `linear-auth.spec.ts`
- [x] A-004 R5: `PlanProjectLabel = "plan"`, `ListProjectsByLabel`, label-preserving `AddProjectLabel`/`RemoveProjectLabel`/`EnsureProjectLabel`, `EnsurePlanSchema` `"project:plan"`, and partitioned `HostCache`/`MultiHostCache` labeled caching are implemented and tested — verified in `internal/linear/{types,client,cache,router}.go` and `-race` tests
- [x] A-005 R6: `GET /api/plans?include_unbound=1` filters unbound plans to `plan`-labeled projects without calling `GetProjectGraph` on unlabeled projects; `GET /api/plans/discover`, `POST /api/plans/{id}/link`, `POST /api/plans/{id}/unlink`, and best-effort bind auto-labeling work end-to-end — verified in `api/{plans,plans_view,router}.go` and `api` `-race` tests
- [x] A-006 R7: `LinkPlanDialog`, `PlansSection` `+` header button / empty-state link button / unbound flyout `Unlink plan`, and `Cmd+K` `Plan: Link Linear project…` work cleanly inside Grid's sidebar and route shell — verified in Vitest and `plans-link-filter.spec.ts`
- [x] A-007 R8: `GET /api/plans/{id}` includes `execution_host` and `POST /api/plans/{id}/execution-host` switches whole-plan host ownership across local and remote Grid (or HexoKit) peers using `/api/grid/host` with `/api/servers` fallback and `X-Grid-Api-Version: 1` — verified in `plans_execution_host.go` and `plans_execution_host_test.go`
- [x] A-008 R9: Desktop `PlanPage`, mobile `MobilePlanView`, and `PlanMapDrawer` expose the **Execution host** selector and live `owner_host` — verified in `plan-page.tsx`, `mobile-plan-view.tsx`, `plan-map-drawer.tsx`, and `plan-page.test.tsx`
- [x] A-009 R10: `/plan/$id` links classify as `kind: "plan"` with `plan` chip + **Open plan** action and navigate the main app directly from both `<GridTerminal>` (`grid-terminal-surface.tsx`) and `TerminalClient` (`app.tsx`) without opening or altering WebView surfaces — verified in Vitest and `terminal-links.spec.ts`
- [x] A-010 R11: `grid plan auth login`, `grid plan list [--all]`, `grid plan link`, `grid plan unlink`, Cobra help, `skill/plan.md`, `docs/specs/api.md`, and `docs/specs/plan-to-plan/spec-plan-machine.md` reflect all updated flows and boundaries — verified in `cmd/grid/plan.go`, specs, and `cmd/grid` `-race` tests

### Behavioral Correctness

- [x] A-011 R6: Locally bound plans remain visible in `GET /api/plans` and `grid plan list` even if they do not carry the `plan` label in Linear, and selecting a project in `LinkPlanDialog` stays on the current route without navigating to `/plan/$id` — verified in `plans_test.go`, `link-plan-dialog.test.tsx`, and `plans-link-filter.spec.ts`
- [x] A-012 R8: Execution host selector is scoped strictly to choosing a plan host (`owner_host` + workspace binding) and does not alter local execution runtime owned by `SHL-153` — verified via diff (`internal/planmachine/` and `internal/operator/` untouched)

### Removal Verification

- [x] A-013 R3: `LINEAR_API_KEY` env var auth symbols (`EnvAPIKey`, `AuthSourceEnv`, `AccountSourceEnv`, `EnvAccountSlug`, `ErrAccountReadOnly`, `env_override`, frontend `"env"` source/UI branches) are completely removed from Linear Plan Machine auth, verified by tests showing `LINEAR_API_KEY` in the environment is ignored while unrelated MCP examples remain intact — verified via repo-wide `rg` and backend/frontend tests

### Scenario Coverage

- [x] A-014 R12: Backend Go `-race` tests pass for `internal/linear`, `internal/settings`, `api` (including two-host execution host routing and multi-org OAuth/link workflows), and `cmd/grid` — verified (`just test-backend-race` on all 7 touched packages, exit 0)
- [x] A-015 R12: Frontend `just check` (TypeScript) and Vitest unit tests pass across Linear auth, Link Plan dialog, PlansSection, palette, PlanPage execution host selector, terminal links, `app.tsx`, and `<GridTerminal>` surface — verified (`just check` 0 errors; 14/14 test files, 271/271 tests passed)
- [x] A-016 R12: Playwright E2E specs (`linear-auth.spec.ts`, `plans-link-filter.spec.ts`, `terminal-links.spec.ts`) carry compliant Test Intent Comments and pass on the isolated throwaway rig — verified (`just test-e2e`, 8/8 passed; all tests carry file headers + `Proves:`/`Steps:` JSDoc)

### Edge Cases & Error Handling

- [x] A-017 R8: `POST /api/plans/{id}/execution-host` refuses with `409 Conflict` when workers/attempts are active or a destination host is unprepared (unconfigured Linear, inaccessible plan, no free user workspace, or workspace bound to another plan), returns `502` on unreachable peers, and rolls back `owner_host` if binding fails mid-flight — verified in `plans_execution_host.go`, `plans.go`, and `plans_execution_host_test.go`
- [x] A-018 R1: `ValidateOAuthRedirectURI` rejects non-loopback `http://`, userinfo, query/fragment, control chars, and >512-byte URIs; `ParseOAuthCallbackInput` rejects mismatched `state` or `?error=` callbacks without leaking secrets — verified in `oauth.go`, `oauth_test.go`, and `linear_auth_test.go`
- [x] A-019 R5: `AddProjectLabel` and `RemoveProjectLabel` preserve all unrelated project labels on Linear projects and handle rate limits (`429` with `Retry-After`) gracefully — verified in `client.go`, `cache.go`, and `-race` tests

### Code Quality

- [x] A-020 Pattern consistency: New Go and TypeScript code follows repository conventions, closed-set typed enums (`exhaustive` lint clean), uniform `GET`/`POST` HTTP routes (Constitution IX), and strict type narrowing (no unsafe `as` casts) — verified via diff inspection and `just lint`
- [x] A-021 No unnecessary duplication: Existing Linear cache/router, plan lock/bind helpers, settings registry, and terminal link utilities are reused without redundant implementations — verified after rework (`terminalLinkChipClass`/`terminalLinkPrimaryLabel` shared in `terminal-links.ts`, `openTerminalPlanLink` shared in `shell.ts`, `linear.IsLoopbackRedirectURI` used in `cmd/grid/plan.go`, and `handlePlanExecutionHost` factored into local/remote/probe helpers)
- [x] A-022 Lint & build hygiene: `just lint` (`golangci-lint`) reports 0 issues, `just check` passes with 0 TS errors, and `just build` succeeds cleanly — verified (`just lint` 0 issues, `just check` 0 errors, `just build` succeeded)

### Security

- [x] A-023 R1: OAuth `code_verifier`, access tokens, refresh tokens, and Personal API keys are never logged, exposed in HTTP responses, or persisted outside `0600` state-home files; all subprocess calls use `exec.CommandContext` with timeouts and no shell strings — verified in `oauth.go`, `accounts.go`, `linear_auth.go`, and diff scan

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/backend/internal/linear/accounts.go:109,154` (`AccountEntry.Metadata` `removable bool` parameter and `AccountMetadata.Removable`) and `app/frontend/src/components/settings-linear-auth.tsx:236-243` (`!account.removable` "Read-only" branch) — every remaining account source (`accounts`, `legacy_oauth`, `legacy_key`) passes `removable: true` after removal of the `LINEAR_API_KEY` env override.
- `app/backend/internal/linear/router.go:46,985` (`RouterClient.EnsureTeamSchema` and `RoutedAccountClient.EnsureTeamSchema`) — `cmd/grid/plan.go` now calls `EnsurePlanSchema`, leaving no remaining call sites for `EnsureTeamSchema` through `RouterClient`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Reuse HexoKit PRs `#1582`, `#1585`, `#1586`, `#1587`, `#1588` as the reference implementation while adapting CLI naming (`grid`), workspace discovery (`/api/grid/host` with `/api/servers` fallback), `X-Grid-Api-Version: 1` on peer writes, and `<GridTerminal>`/`GridTerminalSurface` terminal link handling | Direct inspection of `shllai/grid` shows `#1581`/`#1583` already landed (`d059dbef`, `13196bab`) and Grid differs from HexoKit in those exact four areas | S:90 R:85 A:95 D:90 |
| 2 | Confident | Keep `POST /api/plans/{id}/execution-host` peer probing compatible with both Grid peers (`/api/grid/host`) and legacy HexoKit peers (`/api/servers`) | Allows choosing execution hosts across mixed Grid and HexoKit host entries in `hosts.yaml` without regressing pure-Grid hosts | S:75 R:85 A:90 D:80 |
| 3 | Confident | Run Playwright E2E and demo specs exclusively through `just` recipes (`just test-e2e`, `just demo`) on the isolated throwaway rig | Required by `fab/project/context.md` and Constitution § PR Evidence | S:90 R:95 A:95 D:95 |

3 assumptions (1 certain, 2 confident, 0 tentative).
