# Intake: Port HexoKit Linear OAuth, Plan Label Picker, Host Selector & Link Fixes

**Change**: 261230-quet-linear-oauth-plan-picker-host-links
**Created**: 2026-12-30

## Origin

Initiated from Linear issue **SHL-184** under Plan **Grid Pages** (`960a9fcf1722` — Goal: *One Workspace per host, multiple independent plans*; Authority: `deliver`; Merge mode: `merge-auto`; Base branch: `main`).

> **Issue Brief: SHL-184 — Port HexoKit Linear OAuth, plan label picker, host selector & link fixes**
>
> Port the 2026-12-30 `shllai/hexokit` Linear and Plan PRs cleanly into `shllai/grid`:
>
> * Public Linear OAuth app + universal `shll.ai` copy-paste callback, daemon routes, connected accounts UI & workspace badges, and removal of the `LINEAR_API_KEY` env var auth path (`hexokit` `#1581`, `#1583`, `#1587`, `#1588`).
> * Filter Linear Plans by the `plan` project label and add the Link Plan Picker (`hexokit` `#1586`).
> * Whole-plan execution host selector on the plan view (`hexokit` `#1585` / SHL-182).
> * Open terminal plan links in the main app instead of WebView (`hexokit` `#1582` / SHL-181).
>
> **Completion test:** Backend + frontend unit tests and Playwright/CLI verification confirming OAuth connect flow, `plan` label discovery, host selector, and terminal link opening in Grid.
>
> **In this PR** — Update the Linear connection and plan selection guidance in the specs and CLI help. Scope the selector to choosing a plan host. SHL-153 owns local execution there.

### Baseline Gap Analysis Against `shllai/grid`

Inspection of `shllai/grid` at `main` (`e3d4fd33`) shows:
- **Already largely landed**: `d059dbef` (SHL-165, backend multi-account Linear store, org routing, and `/api/linear/auth/*` routes — HexoKit `#1581`) and `13196bab` (SHL-133 / `grid#5`, `LinearAuthSettingsCard`, multi-org plan badges, and `useLinearAuthStatus` — HexoKit `#1583`) are already present in `grid`. Remaining work on `#1581`/`#1583` is verifying parity and updating them cleanly with `#1587`/`#1588`.
- **Not yet ported**: HexoKit `#1587` (default public PKCE OAuth app + `https://shll.ai/oauth/linear/callback/` copy-paste callback), `#1588` (removal of `LINEAR_API_KEY` env var auth path), `#1586` (`plan` project label filter + `LinkPlanDialog` picker + `grid plan link`/`unlink`), `#1585` (whole-plan execution host selector), and `#1582` (opening `/plan/$id` terminal links in the main app instead of a WebView).
- **Grid-specific adaptations required** (do not blindly copy HexoKit assumptions):
  1. Grid CLI binary is `grid` (`app/backend/cmd/grid/`), not `xk`, and Grid workspaces are stored in SQLite (`state.db` via `internal/gridstore`, `s.useGridPlans() == true`), not solely tmux servers.
  2. Remote peer workspace discovery in `POST /api/plans/{id}/execution-host` must probe Grid's `GET /api/grid/host` first (reading non-protected `workspaces[].slug`) and fall back to `GET /api/servers` only for legacy HexoKit peers, while sending `X-Grid-Api-Version: 1` on mutating peer `POST` calls.
  3. Terminal links in Grid originate from **both** `<GridTerminal>` (`app/frontend/src/components/grid-terminal/grid-terminal.tsx` + `app/frontend/src/components/grid/surfaces/grid-terminal-surface.tsx`) **and** `TerminalClient` (`app/frontend/src/components/terminal-client.tsx` + `app/frontend/src/app.tsx`), so `/plan/$id` classification and in-app navigation must cover both surfaces.
  4. Scope the execution host selector strictly to choosing a plan host; `SHL-153` owns local plan execution on Grid.

## Why

1. **Out-of-the-box Linear OAuth for all users and remote hosts**: Today Grid ships with `linear.oauth_client_id = ""`, blocking non-owner Linear members in workspaces where API key creation is restricted, and derives daemon-specific callback URLs that fail Linear's exact-match Redirect URI check on remote VMs/Tailscale hosts. Shipping the shared public PKCE OAuth app (`d589592c7c30a8d3e8712eee9bd6f70b`) with the universal `https://shll.ai/oauth/linear/callback/` copy-paste page eliminates per-VM registration and SSH tunnels while keeping custom org overrides intact.
2. **Single, explicit credential model without hidden env overrides**: Reading `LINEAR_API_KEY` from process environment variables creates read-only synthetic `env` accounts that cannot be removed in Settings, diverge between interactive shells and supervised `gridd` daemons, and complicate multi-org routing. Removing the `LINEAR_API_KEY` env var auth path standardizes Linear auth on Settings (`Connect with Linear (OAuth)` / `Add Personal API Key`) and CLI (`grid plan auth login` / `grid plan auth set -`).
3. **Eliminate sidebar plan noise and Linear API rate-limit burn**: Unfiltered unbound plan discovery (`GET /api/plans?include_unbound=1`) fetches up to 50 Linear projects per connected org and runs `GetProjectGraph` on every one, flooding the sidebar with unrelated projects and exhausting GraphQL quota. Filtering unbound discovery to the workspace-level `plan` Linear Project Label (always keeping locally bound plans visible) plus an on-demand `Link Plan…` picker keeps Linear as the durable cross-host source of truth (Constitution II) with zero unnecessary graph hydrations.
4. **Multi-host plan placement**: Letting users select which configured host owns a plan directly from the Plan page (reusing Linear `## Policy` `owner_host` fencing and workspace plan bindings) enables running separate plans on separate hosts without overloading a single machine, while safely refusing switches while workers are active or destination hosts are unprepared.
5. **Prevent terminal plan links from hijacking WebView tiles**: Clicking a `/plan/$id` link printed inside a Grid terminal (`<GridTerminal>` or `TerminalClient`) currently falls through to WebView/external opening instead of navigating the main app directly to `/plan/$id`.

## What Changes

### 1. Default Linear Public OAuth App & Universal `shll.ai` Copy-Paste Callback (HexoKit `#1587`, `#1581`/`#1583` parity)

- **Linear OAuth defaults & helpers (`app/backend/internal/linear/oauth.go`, `auth.go`)**:
  - Add constants:
    - `DefaultOAuthClientID = "d589592c7c30a8d3e8712eee9bd6f70b"`
    - `DefaultOAuthRedirectURI = "https://shll.ai/oauth/linear/callback/"`
    - `EnvOAuthRedirectURI = "LINEAR_OAUTH_REDIRECT_URI"`
  - Add `ValidateOAuthRedirectURI(raw string) (*url.URL, error)` accepting `https://` (any valid host) or loopback `http://` (`127.0.0.1`, `localhost`, `::1`), rejecting userinfo, query, fragment, whitespace, and control characters (max 512 bytes).
  - Add `ParseOAuthCallbackInput(raw, expectedState string) (code, state string, err error)` accepting either a full pasted callback URL (`https://shll.ai/oauth/linear/callback/?code=...&state=...`, checking `?error=` and verifying `state == expectedState` when non-empty) or a raw authorization code.
  - Add `RunOAuthPKCEManualLogin(ctx, cfg, in io.Reader)` (manual paste flow for non-loopback `https://` redirect URIs) while preserving loopback HTTP listener mode when `--port > 0` or an explicit loopback `--redirect-uri` is given.
- **Settings registry (`app/backend/internal/settings/settings.go`)**:
  - Add `LinearOAuthRedirectURI string` and register `linear.oauth_redirect_uri` (kind `"string"`, default `""`, category `"connectivity"`, `ui: false`, `live: true`), validated with `ValidateOAuthRedirectURI` when non-empty.
  - Update `linear.oauth_client_id` description to note that blank uses the built-in public Linear OAuth app.
- **Daemon HTTP auth routes (`app/backend/api/linear_auth.go`)**:
  - Client ID resolution precedence: explicit request `client_id` > `LINEAR_OAUTH_CLIENT_ID` > `settings.Load().LinearOAuthClientID` (or test hook) > `linear.DefaultOAuthClientID`.
  - Redirect URI resolution precedence: explicit request `redirect_uri` > `LINEAR_OAUTH_REDIRECT_URI` > `settings.Load().LinearOAuthRedirectURI` (or test hook) > `linear.DefaultOAuthRedirectURI` (validated via `ValidateOAuthRedirectURI`).
  - Extend `GET /api/linear/auth/status` with additive non-secret fields:
    - `oauth_client_id_configured: bool` (`true` out of the box)
    - `using_default_oauth_app: bool` (`true` when using `DefaultOAuthClientID` without custom override)
    - `oauth_redirect_uri: string` (effective resolved redirect URI)
  - Keep `POST /api/linear/auth/oauth/start`, `POST /api/linear/auth/oauth/complete`, and `GET /api/linear/auth/oauth/callback` intact (including `postMessage` popup callback for custom apps).
- **CLI (`app/backend/cmd/grid/plan.go`)**:
  - Update `grid plan auth login` to default to `DefaultOAuthClientID` and `DefaultOAuthRedirectURI` (`https://shll.ai/oauth/linear/callback/`) in manual stdin-paste mode: prints the authorize URL, opens the browser locally unless `--no-browser` or SSH (`SSH_CONNECTION`/`SSH_TTY`), reads the pasted callback URL or code from `cmd.InOrStdin()`, validates `state`, exchanges PKCE, discovers org via `Viewer`, and saves to `linear-accounts.json` (`0600`).
  - Keep `--port > 0` or explicit loopback `--redirect-uri` routed to the loopback listener, and preserve `--json` behavior.
- **Frontend (`app/frontend/src/api/client.ts`, `app/frontend/src/components/settings-linear-auth.tsx`)**:
  - Extend `LinearAuthStatus` with optional `using_default_oauth_app?: boolean` and `oauth_redirect_uri?: string`.
  - Make **Connect with Linear (OAuth)** work immediately with zero config: calls `startLinearOAuth()`, opens Linear in a new tab (`window.open(..., "_blank", "noopener,noreferrer")`), and immediately opens + auto-focuses the 2-step `shll.ai` copy-paste completion panel (with Enter submit and clear success/error feedback).
  - Replace the always-visible Client ID input with a collapsed **Custom OAuth app** toggle (`linear-oauth-custom-toggle`) containing `linear.oauth_client_id` and `linear.oauth_redirect_uri` inputs and showing whether the built-in or custom OAuth app is active.
  - Keep collapsed **Add Personal API Key** secondary flow and verify connected accounts list, rate-limit headroom, reconnect, disconnect, and multi-org workspace badges (`#1583`) work cleanly end-to-end.

### 2. Remove `LINEAR_API_KEY` Environment Variable Auth Path (HexoKit `#1588`)

- **Backend (`app/backend/internal/linear/`, `app/backend/api/linear_auth.go`, `app/backend/cmd/grid/plan.go`, `app/backend/cmd/grid/doctor.go`, `app/backend/internal/apphome/apphome.go`)**:
  - Remove `EnvAPIKey`, `AuthSourceEnv`, `AccountSourceEnv`, `EnvAccountSlug`, `ErrAccountReadOnly`, and `env_override` from credential resolution, account listing/removal, router guards, `/api/linear/auth/*` responses, `grid plan auth status`, and `grid doctor`.
  - Drop the unused `envOverride` bool return from `AccountStore.ListAccounts()` and `AccountStore.ResolveAccounts()`.
  - Update `ErrNoAPIKey`, `grid plan auth status`, and `grid doctor` hints to instruct users to run `grid plan auth login`, `grid plan auth set -`, or connect via Settings (no mention of `LINEAR_API_KEY`).
  - Update backend tests to verify that setting `LINEAR_API_KEY` in the process environment is ignored while stored OAuth credentials and Personal API keys continue working.
  - Leave unrelated MCP server configuration examples (`LINEAR_API_KEY` used as a sample third-party MCP env var in `settings-agent-mcp.tsx`, `api/gig_mcp_test.go`, `internal/gigfacts/mcp_test.go`, and `client.test.ts`) untouched.
- **Frontend (`app/frontend/src/api/client.ts`, `app/frontend/src/components/settings-linear-auth.tsx`, tests)**:
  - Remove `"env"` from `LinearAccountSource`, remove `env_override` from `LinearAuthStatus`, and remove the read-only `LINEAR_API_KEY` / `env` badge and label branches from `LinearAuthSettingsCard`.

### 3. Filter Linear Plans by `plan` Project Label & Link Plan Picker (HexoKit `#1586`)

- **Linear client & caches (`app/backend/internal/linear/types.go`, `client.go`, `cache.go`, `router.go`)**:
  - Add constants `PlanProjectLabel = "plan"` and `PlanProjectLabelColor = "#22c55e"`.
  - Add `Labels []string` (`json:"labels,omitempty"`) and `HasLabel(name string) bool` (case-insensitive) to `ProjectSummary`.
  - Update `Client.ListProjects` to select `labels(first: 20) { nodes { name } }`.
  - Add `Client.ListProjectsByLabel(ctx, label)` using server-side GraphQL filtering (`projects(first: 50, filter: { labels: { some: { name: { eqIgnoreCase: $label } } } })`) sorted by `UpdatedAt` descending.
  - Add `ListProjectLabels`, `EnsureProjectLabel`, `AddProjectLabel` (preserving all existing project label IDs via `projectUpdate`), and `RemoveProjectLabel` (stripping matching label IDs while preserving all others).
  - Extend `EnsurePlanSchema` (`grid plan init`) to ensure the workspace `plan` project label exists (reporting `"project:plan"` in `CreatedLabels`/`ExistedLabels`).
  - Add `LabeledProjectFetcher` interface, `HostCache.ListProjectsByLabel` (30s TTL, singleflight, rate-limit pause/stale fallback, fallback filter when stub does not implement `LabeledProjectFetcher`), and `MultiHostCache.ListProjectsByLabelAll` (concurrent per-org fan-out, `slugToOrg` index update, graceful per-account degradation).
- **Backend HTTP API (`app/backend/api/plans.go`, `plans_view.go`, `router.go`)**:
  - `GET /api/plans?include_unbound=1`: always include locally bound plans first (even if unlabeled); fetch unbound projects via `ListProjectsByLabelAll(..., PlanProjectLabel)` / `ListProjectsByLabel(..., PlanProjectLabel)` so unlabeled projects never trigger `GetProjectGraph`. Exclude terminal project states (`completed`, `canceled`, `cancelled`).
  - `GET /api/plans/discover` (optional `?account=<org>&q=<query>`): lightweight discovery using cached `ListProjectsAll` / `ListProjects` (**zero `GetProjectGraph` calls**), excluding terminal states, joining `planBindings`, returning `{ configured, projects: [{ slug_id, name, state, url, org_slug?, org_name?, updated_at, linked, bound_workspaces? }] }`.
  - `POST /api/plans/{id}/link` (optional `?account=<org>` or body `{"account": "<org>"}`): acquires per-project lock, calls `AddProjectLabel(..., "plan", ...)`, invalidates projects cache, broadcasts `event: plans`, returns `{ slug_id, name, org_slug?, org_name?, label: "plan", linked: true, changed }`.
  - `POST /api/plans/{id}/unlink`: symmetric removal returning `{ ..., label: "plan", linked: false, changed }`.
  - `POST /api/plans/{id}/bind`: best-effort calls `AddProjectLabel(..., "plan", ...)` after binding; logs a warning and still succeeds if labeling fails.
- **CLI (`app/backend/cmd/grid/plan.go`)**:
  - `grid plan list [--account <org>] [--all] [--json]`: defaults to locally bound + `plan`-labeled projects; `--all` lists all accessible Linear projects; `planListRow` includes `linked: bool`.
  - Add `grid plan link <project-id-or-url> [--account <org>] [--json]` and `grid plan unlink <project-id-or-url> [--account <org>] [--json]` (daemon-first via HTTP API with direct Linear fallback).
- **Frontend (`app/frontend/src/api/client.ts`, `components/plan/link-plan-dialog.tsx`, `components/sidebar/plans-section.tsx`, `contexts/plan-context.tsx`, `lib/palette/plan.ts`, `hooks/use-global-palette-actions.ts`)**:
  - Add `discoverPlans`, `linkPlan`, `unlinkPlan` API client functions and types.
  - Add `LinkPlanDialog` mounted by `PlanProvider`: lists active projects across connected orgs with search + org filter, shows `Linked`/`Bound` badges, clicking a project attaches the `plan` label and refreshes the sidebar without navigating away.
  - Update `PlansSection` (mounted in `GridSidebar` via `GridSidebarPlans`): add `+` Link Plan header button, `No linked plans` empty-state link button, and `Unlink plan` action on unbound plan flyout cards.
  - Register `Plan: Link Linear project…` in the `Cmd+K` command palette.

### 4. Whole-Plan Execution Host Selector (HexoKit `#1585` / SHL-182, scoped to host selection)

- **Scope boundary**: This PR scopes the selector strictly to choosing which host owns the plan (`owner_host` + workspace binding). Local plan execution on Grid remains owned by `SHL-153` and is out of scope here.
- **Backend (`app/backend/api/plans_execution_host.go`, `plans.go`, `plans_view.go`, `router.go`)**:
  - Attach `execution_host` to `GET /api/plans/{id}`:
    ```json
    {
      "current": "mac-mini",
      "owner_host": "mac-mini",
      "local_host": "mac-mini",
      "is_local": true,
      "active_workers": [],
      "local_active_attempts": [],
      "hosts": [
        { "name": "mac-mini", "canonical_url": "...", "is_local": true, "configured": true },
        { "name": "aws-01", "url": "...", "canonical_url": "...", "is_local": false, "configured": true }
      ]
    }
    ```
    Default `current` to the local host when `owner_host` is unset.
  - Register `POST /api/plans/{id}/execution-host` (`{ host, workspace? }`):
    - Acquires shared `"content:" + proj.SlugID` lock and fetches a fresh `GetProjectGraph`.
    - Checks active workers (fresh Linear frontier `Running` + local Autopilot active attempts + best-effort previous remote owner `local_active_attempts`). Refuses with `409 Conflict` if any workers are active.
    - For local destination: selects an eligible local user workspace via `s.planListServers(ctx)` (`sv.Store().ListUserWorkspaceSlugs()` — reusing already-bound workspace or choosing an unbound workspace without hijacking workspaces bound to other plans), calls `bindPlanLocked(..., takeover: true)` (with `owner_host` rollback if `planBindProject` fails), wakes/kicks bound workspace, invalidates cache, best-effort refreshes previous remote host, and broadcasts `event: plans`.
    - For remote destination: probes `/api/health` (`502` on unavailable), probes `GET <peer>/api/plans/{ref}` (`409` if Linear unconfigured or plan inaccessible, `429` if rate-limited, `409` if peer has active attempts), discovers eligible remote workspaces by probing `GET <peer>/api/grid/host` first (extracting non-protected `workspaces[].slug`) and falling back to `GET <peer>/api/servers` (`[{ name }]`) when `404`/`503` (HexoKit peer compatibility), checks `GET <peer>/api/plans` bindings so no other plan's workspace is hijacked (`409` if unprepared), delegates binding to `POST <peer>/api/plans/{ref}/bind` (`{ server: chosenWS, takeover: true }`, sending `X-Grid-Api-Version: 1`), invalidates local cache, best-effort refreshes any replaced remote host, and broadcasts `event: plans`.
- **Frontend (`app/frontend/src/api/client.ts`, `components/plan/plan-page.tsx`, `components/plan/mobile-plan-view.tsx`, `components/plan/plan-map-drawer.tsx`)**:
  - Add `PlanExecutionHostOption`, `PlanExecutionHostView`, `PlanExecutionHostResponse` types and `setPlanExecutionHost()` API helper.
  - Render **Execution host** `<select>` in desktop `PlanPage` header and mobile `MobilePlanView` header, showing the active host, disabling with an explicit explanation when `active_workers.length > 0`, and reverting + showing a `role="alert"` error banner on failure.
  - Surface `owner_host` in `PlanMapDrawer` under `## Policy (Live)`.

### 5. Open Terminal Plan Links in Main App Instead of WebView (HexoKit `#1582` / SHL-181 + Grid Terminal)

- **Shared plan address helpers (`app/frontend/src/lib/plan-address.ts`)**:
  - Export `isValidPlanId` and `planRoutePath` (preserving supported query params `?plan=queue`, `?settings=...` and `#hash` deep links).
- **Terminal link classification (`app/frontend/src/lib/terminal-links.ts`)**:
  - Add `kind: "plan"` to `TerminalLinkClassification` (`{ kind: "plan", chip: "plan", scope: "self" | "remote", planId, path, hostId?, hostName? }`).
  - Classify recognized `/plan/$id` links **before** canonical tab, loopback proxy, and external/WebView fallbacks — matching canonical host URLs, current app origins, same-port loopback aliases (`127.0.0.1`, `localhost`, `[::1]`), and Desktop Shell host identities (`current`/`active` and registered remote hosts).
- **In-app navigation across ALL Grid terminal surfaces**:
  - `app/frontend/src/components/grid/surfaces/grid-terminal-surface.tsx`: call `useShellTerminalLinkHosts()`, pass `shellHosts` to `classifyTerminalLink`, and handle `classification.kind === "plan"` — for `scope === "self"`, navigate the main app to `/plan/$id` (preserving search/hash) without creating or replacing any webview surface; for `scope === "remote"` in Electron shell, open on the target host via `openShellHostPath`/`switchShellServer`.
  - `app/frontend/src/components/grid-terminal/grid-terminal.tsx`: pass `useShellTerminalLinkHosts()` to `classifyTerminalLink` so hover cards on `<GridTerminal>` classify remote/shell plan links identically.
  - `app/frontend/src/app.tsx`: handle `classification.kind === "plan"` in the root `TERMINAL_LINK_EVENT` listener (covering `TerminalClient` / quake / operator panes) so clicking navigates once to `/plan/$id`, Back restores the terminal intact, and no WebView tab/tile or extra window opens.
- **Link hover card & mobile bar (`app/frontend/src/components/terminal-link-card.tsx`, `app/frontend/src/components/terminal-link-bar.tsx`)**:
  - Render `plan` chip styling and **Open plan** as the primary action while preserving **Open** (external) and **Copy**.

### 6. Specs, CLI Help & Skill Docs

- Update `docs/specs/api.md` (Plans section: OAuth/Personal API key storage without `LINEAR_API_KEY`, `/api/linear/auth/*` contract, `plan` label discovery, `/api/plans/discover`, `/api/plans/{id}/link`, `/api/plans/{id}/unlink`, `/api/plans/{id}/execution-host`).
- Update `docs/specs/plan-to-plan/spec-plan-machine.md` (Linear connection guidance without `LINEAR_API_KEY`, `plan` label selection + `link`/`unlink`, and host selector guidance noting local execution boundary).
- Update `app/backend/cmd/grid/plan.go` Cobra `Short`/`Long` help text and `app/backend/cmd/grid/skill/plan.md` + `docs/site/skill/plan.md` to reflect `grid` Linear OAuth / Personal API key connection (no `LINEAR_API_KEY`), `plan` label filtering (`--all`, `grid plan link`/`unlink`), and plan host selection.

## Affected Memory

- `hexokit/plan-machine`: (modify) Document default public PKCE OAuth app + `shll.ai` callback, removal of `LINEAR_API_KEY` env auth path, `plan` project label filtering + `link`/`unlink`/`discover`, and whole-plan execution host selection (`execution_host`).
- `hexokit/api-and-sockets`: (modify) Document updated `/api/linear/auth/status` metadata (`using_default_oauth_app`, `oauth_redirect_uri`), removal of `env_override`/`env` source, `GET /api/plans/discover`, `POST /api/plans/{id}/link`, `POST /api/plans/{id}/unlink`, and `POST /api/plans/{id}/execution-host`.
- `hexokit/configuration`: (modify) Document `linear.oauth_redirect_uri` setting and default public PKCE OAuth app fallback on `linear.oauth_client_id`.
- `hexokit/ui/dialogs-and-state`: (modify) Document zero-config Linear OAuth flow, collapsed Custom OAuth app disclosure, removal of `env` account treatment, and `LinkPlanDialog` mounted by `PlanProvider`.
- `hexokit/ui/sidebar`: (modify) Document `PlansSection` `+` Link Plan header button, empty-state link button, and unbound flyout `Unlink plan` action.
- `hexokit/ui/keyboard-and-palette`: (modify) Document `Plan: Link Linear project…` command palette entry.
- `hexokit/ui/grid-terminal`: (modify) Document `/plan/$id` terminal link classification and in-app navigation from `<GridTerminal>` / `GridTerminalSurface` without opening a WebView.
- `hexokit/ui/terminal`: (modify) Document `/plan/$id` terminal link classification (`plan` chip, `Open plan` primary action) and in-app navigation from `TerminalClient`.

## Impact

- **Backend (`app/backend/`)**: `internal/linear/` (`oauth.go`, `auth.go`, `accounts.go`, `types.go`, `client.go`, `cache.go`, `router.go` + tests), `internal/settings/` (`settings.go` + tests), `internal/apphome/apphome.go`, `api/` (`linear_auth.go`, `plans.go`, `plans_view.go`, `plans_execution_host.go`, `router.go` + tests), `cmd/grid/` (`plan.go`, `doctor.go`, `skill/plan.md` + tests), `tests/demo/`.
- **Frontend (`app/frontend/`)**: `src/api/client.ts`, `src/components/settings-linear-auth.tsx`, `src/components/plan/` (`link-plan-dialog.tsx`, `plan-page.tsx`, `mobile-plan-view.tsx`, `plan-map-drawer.tsx`), `src/components/sidebar/plans-section.tsx`, `src/contexts/plan-context.tsx`, `src/lib/palette/plan.ts`, `src/hooks/use-global-palette-actions.ts`, `src/lib/plan-address.ts`, `src/lib/terminal-links.ts`, `src/components/terminal-link-card.tsx`, `src/components/terminal-link-bar.tsx`, `src/components/grid/surfaces/grid-terminal-surface.tsx`, `src/components/grid-terminal/grid-terminal.tsx`, `src/app.tsx`, plus colocated Vitest unit tests, Playwright E2E specs (`linear-auth.spec.ts`, `plans-link-filter.spec.ts`, `terminal-links.spec.ts`), and `just demo` specs.
- **Docs**: `docs/specs/api.md`, `docs/specs/plan-to-plan/spec-plan-machine.md`, `docs/site/skill/plan.md`, and memory files listed above.

## Open Questions

None — all design choices are anchored by SHL-184, the upstream `shllai/hexokit` PRs (`#1581`–`#1588`), and `shllai/grid`'s existing architecture.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Reuse the shared public PKCE OAuth client ID (`d589592c7c30a8d3e8712eee9bd6f70b`) and `https://shll.ai/oauth/linear/callback/` redirect URI as Grid's defaults while preserving `linear.oauth_client_id` / `linear.oauth_redirect_uri` overrides | Explicitly mandated by SHL-184 and HexoKit PR #1587 (designed specifically to be shared across HexoKit and Grid) | S:95 R:90 A:95 D:95 |
| 2 | Certain | Remove the `LINEAR_API_KEY` env var auth path from Grid's Linear Plan Machine auth while leaving unrelated third-party MCP example strings untouched | Explicitly mandated by SHL-184 and HexoKit PR #1588; MCP server env examples are an unrelated feature | S:95 R:85 A:95 D:95 |
| 3 | Certain | Use workspace-level Linear Project Label `"plan"` (`#22c55e`) for unbound plan filtering while always keeping locally bound plans visible | Explicitly mandated by SHL-184 and HexoKit PR #1586 | S:95 R:90 A:95 D:95 |
| 4 | Certain | Scope the execution host selector strictly to choosing a plan host (`owner_host` + workspace binding) without modifying local plan execution mechanics | Explicitly specified in SHL-184 ("Scope the selector to choosing a plan host. SHL-153 owns local execution there.") | S:95 R:85 A:95 D:95 |
| 5 | Confident | Probe remote peer workspaces via `GET /api/grid/host` first (non-protected `workspaces[].slug`) with fallback to `GET /api/servers` on `404`/`503`, and attach `X-Grid-Api-Version: 1` on mutating peer `POST` calls | Grid stores user workspaces in `state.db` (`GET /api/grid/host`) rather than tmux (`GET /api/servers`), and `apiVersionGuardMiddleware` governs mutating `/api/*` requests; falling back to `/api/servers` preserves interoperability with HexoKit peers | S:75 R:85 A:90 D:80 |
| 6 | Confident | Handle `kind: "plan"` terminal links in both `<GridTerminal>` (`grid-terminal-surface.tsx` + `grid-terminal.tsx`) and `TerminalClient` (`app.tsx`) using `useShellTerminalLinkHosts()` | Grid's primary workspace terminal is `<GridTerminal>` whose document-level listener runs before `window` in `app.tsx`, so both paths must classify and navigate `/plan/$id` links directly without opening a WebView | S:85 R:90 A:95 D:90 |
| 7 | Confident | Preserve `#1581`/`#1583` implementations already landed in `grid` (`d059dbef`, `13196bab`) and apply only missing deltas, `#1587`/`#1588` updates, and Grid CLI/spec alignment | Codebase inspection confirms multi-account store, `/api/linear/auth/*`, `LinearAuthSettingsCard`, and multi-org badges already exist in `grid` | S:85 R:90 A:95 D:85 |

7 assumptions (4 certain, 3 confident, 0 tentative, 0 unresolved).
