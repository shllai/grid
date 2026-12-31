# Plan: Self-Hosted HTTPS Tab Links, Grid.app Handoff, and Legacy View Removal

**Change**: 261231-zt4b-https-tab-links-handoff-cleanup
**Intake**: `intake.md`

## Requirements

### Canonical Tab Routing & Address Resolution

#### R1: Strict Canonical HTTPS Tab URL Grammar
The system SHALL recognize and validate canonical Tab URLs of the exact form `https://<registered-fqdn>[:port]/tab_<12>` across Go (`internal/gridv2`), Electron (`app/desktop/src/grid-v2-contract.ts`, `deep-link.ts`, `window-open.ts`), React (`app/frontend/src/types/grid-v2.ts`, `router.tsx`, `lib/tab-ref.ts`, `lib/terminal-links.ts`, `lib/palette/tab-link.ts`), and the `grid` CLI, where `<12>` is 12 lowercase Crockford Base32 characters (`0123456789abcdefghjkmnpqrstvwxyz`), the scheme is `https`, the hostname is a lowercase DNS FQDN (including full Tailscale `*.ts.net` names), nondefault ports are preserved, and default `:443` is omitted. The system MUST reject short-name expansion, central domains, `/_grid/` prefixes, extra path segments, trailing slashes, query strings, fragments, userinfo, IP literals, non-HTTPS schemes, and legacy/internal IDs (`ws_`, `stk_`, `sfc_`, `res_`, `pane_`). The launcher scheme (`grid://`) MUST NEVER be exposed as a second shareable address.

- **GIVEN** a canonical URL `https://grid.example.org/tab_7kf3m9x2qp4d` or `https://grid.example.org:8443/tab_7kf3m9x2qp4d`
- **WHEN** parsed by backend, desktop, frontend, or CLI parsers
- **THEN** it resolves to `{ origin: "https://grid.example.org" (or ":8443"), tabId: "tab_7kf3m9x2qp4d" }`
- **AND** invalid forms (`https://grid/tab_7kf3m9x2qp4d`, `https://grid.example.org/_grid/tab_7kf3m9x2qp4d`, `http://grid.example.org/tab_7kf3m9x2qp4d`, `https://grid.example.org/tab_7kf3m9x2qp4d/extra`, `https://grid.example.org/tab_7kf3m9x2qp4d?foo=1`, `grid://open?url=...` as a shared link) are rejected.

#### R2: Registered-Origin Resolution Without Active-Host Fallback
For any canonical HTTPS Tab URL, Grid.app, the web SPA, and the `grid` CLI SHALL resolve the URL's normalized HTTPS origin strictly against registered host entries (`url` or `canonical_url`) and MUST NEVER infer the target host from the viewer's currently active host or CLI default host. Bare `tab_<12>` IDs SHALL remain usable wherever an unambiguous host context exists (CLI `--host` / `default_host` / local host, or active host in Command Palette). Unrelated routes and external sites (including arbitrary external URLs whose pathname happens to match `/tab_<12>`) MUST be left alone with zero Grid privileges.

- **GIVEN** registered Host A (`https://host-a.example.org`) is active and registered Host B (`https://host-b.example.org`) owns `tab_7kf3m9x2qp4d`, while `https://unknown.example.org` is unregistered
- **WHEN** the user opens `https://host-b.example.org/tab_7kf3m9x2qp4d`
- **THEN** Grid resolves Host B, preserves Host A's Page/Pane layout and selection, switches to Host B, and focuses `tab_7kf3m9x2qp4d` on its current Page and Pane
- **WHEN** the user opens `https://unknown.example.org/tab_7kf3m9x2qp4d` via `grid://open?url=...`, CLI, or Command Palette
- **THEN** Grid fails visibly reporting that `https://unknown.example.org` is not a registered Grid host and does NOT fall back to Host A
- **WHEN** a user clicks `https://external.example.com/tab_7kf3m9x2qp4d` inside a terminal or web view
- **THEN** it receives no Grid privileges and is handled as a normal external URL.

### Browser-to-Desktop Handoff (`gridd`)

#### R3: Minimal Headless HTML Launch Page on `GET /tab_<12>`
Headless `gridd` (`ServerModeHeadless`) SHALL serve a minimal, self-contained HTML handoff page directly on `GET /tab_<12>` whenever the path strictly satisfies `gridv2.IsCanonicalTabPath(r.URL.Path)` and the host has a valid registered HTTPS FQDN `CanonicalOrigin`. The page MUST NOT require a hosted SPA bundle, public link service, Apple Universal Links / domain association, or browser bearer authentication, and MUST NOT leak private Tab metadata (titles, terminal contents, or existence) to unauthenticated requests. Invalid Tab paths (`/_grid/...`, `/tab_bad`, `/tab_<12>/extra`) and unrelated routes MUST NOT trigger the handoff page (returning standard `404 headless_server` or their normal handlers).

- **GIVEN** a headless `gridd` server with trusted `CanonicalOrigin` `https://grid.example.org:8443`
- **WHEN** a browser requests `GET /tab_7kf3m9x2qp4d`
- **THEN** `gridd` responds `200 OK` (`Content-Type: text/html; charset=utf-8`, `Cache-Control: no-store`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, strict CSP) with minimal HTML containing **Open in Grid** and **Download Grid** actions
- **WHEN** a browser requests `GET /tab_invalid`, `GET /_grid/tab_7kf3m9x2qp4d`, or `GET /tab_7kf3m9x2qp4d/sub`
- **THEN** `gridd` responds `404` (`headless_server`) and leaves `/api/*`, `/code/*`, `/present/*`, `/files/*`, `/proxy/*`, `/ws/*`, and `/mcp` untouched.

#### R4: Trusted Launch Target Construction & Blocked/Missing-App Fallback
The `gridd` handoff page SHALL build the **Open in Grid** launcher href strictly from the server's trusted registered `CanonicalOrigin` and the validated `tab_<12>` path segment as `grid://open?url=<percent-encoded-canonical-HTTPS-URL>`, ignoring untrusted `Host` / `X-Forwarded-Host` headers and rejecting arbitrary redirect or query parameters. When the host has no registered HTTPS FQDN origin, `gridd` SHALL fail closed without emitting a forged `grid://` URL. The page SHALL offer **Download Grid** (`https://github.com/shllai/grid/releases/latest`) alongside **Open in Grid**, trigger a safe non-destructive automatic launch attempt on load, and keep both actions visibly rendered and usable if automatic launch is blocked, declined, or Grid.app is missing.

- **GIVEN** a request `GET /tab_7kf3m9x2qp4d` with spoofed `Host: evil.example.com` or `X-Forwarded-Host: evil.example.com` on a `gridd` with trusted `CanonicalOrigin` `https://grid.example.org`
- **WHEN** `gridd` renders the launch page
- **THEN** the **Open in Grid** `href` is strictly `grid://open?url=https%3A%2F%2Fgrid.example.org%2Ftab_7kf3m9x2qp4d`
- **AND** **Download Grid** links to `https://github.com/shllai/grid/releases/latest`
- **AND** if automatic `grid://` launch is blocked or declined by the browser, the page stays intact with both buttons clickable
- **WHEN** `GET /tab_7kf3m9x2qp4d?redirect=https://evil.example.com` or `?url=javascript:alert(1)` is requested
- **THEN** `gridd` rejects the request (`400 Bad Request`) rather than echoing or redirecting to arbitrary targets.

### Electron (`Grid.app`) Deep-Link Revalidation & Handoff

#### R5: Electron Strict `grid://open` Revalidation, Auth Retention & Error Visibility
Electron (`app/desktop/src/deep-link.ts`, `window-open.ts`, `main.ts`, `preload.ts`) SHALL revalidate every incoming `grid://open?url=<encoded>` deep link (via `open-url`, `second-instance`, and startup `argv`) and every in-app canonical Tab URL click:
1. Only `grid://open?url=<percent-encoded-canonical-HTTPS-URL>` with no unexpected query params and a strictly valid `https://<fqdn>[:port]/tab_<12>` target is accepted; arbitrary redirect targets (`http://`, `javascript:`, `file:`, `/_grid/`, extra paths/queries/fragments, IP literals, short hostnames) MUST be rejected.
2. The origin MUST resolve strictly against registered hosts (`hosts.yaml` / `hosts.json` `url` or `canonicalUrl`) without falling back to the active host.
3. Matched hosts switch/focus in the target main window (preserving outgoing host view/layout/selection), navigate to `/tab_<12>`, and retain normal authentication (`401` token prompt), TLS/cert diagnostics, API v2 negotiation, and offline host reporting.
4. Rejected `grid://open` payloads or unregistered origins MUST surface a visible error notification in Grid.app via IPC (`deeplink:error`) without substituting the active host.

- **GIVEN** Grid.app is viewing Host A and receives `grid://open?url=https%3A%2F%2Fhost-b.example.org%2Ftab_7kf3m9x2qp4d`
- **WHEN** Host B is registered
- **THEN** Electron switches to Host B, navigates Host B's view to `/tab_7kf3m9x2qp4d`, preserves Host A's view and selection, and enforces Host B's normal auth (`401` prompt if required)
- **WHEN** Grid.app receives `grid://open?url=https%3A%2F%2Funregistered.example.org%2Ftab_7kf3m9x2qp4d` or `grid://open?url=javascript%3Aalert(1)`
- **THEN** Electron rejects the handoff, leaves Host A untouched (no fallback), and displays a visible error diagnostic in the UI.

### Frontend Canonical Route & Tab Focus

#### R6: Frontend `/tab_<12>` Route, Cross-Host Focus, Move/Restart Survival & Visible Failure
`app/frontend/src/router.tsx`, `GridV2ShellEntry`, and `GridV2WorkspaceProvider` SHALL recognize exact single-segment `/tab_<12>` URLs, resolve the Tab on the target host via `GET /api/grid/resolve?target=<tab_id>` (and workspace state), and focus the Tab's **current** Page and Pane (`POST /api/grid/workspace/select`), so the exact same canonical URL continues resolving and focusing the Tab after a same-host Page/Pane move or a `gridd` restart. Missing or durably retired Tabs (`404 not_found`, `retired: true`), offline/unavailable hosts, and unregistered origins MUST display clear visible error banners/panels without falling back to another Tab, Page, or host. Invalid paths (`/tab_bad`, `/tab_<12>/extra`, `/_grid/tab_<12>`, `/<server>/<window>`, `/board/<name>`) MUST render `NotFoundPage`.

- **GIVEN** `tab_7kf3m9x2qp4d` is created on Page 1, moved to Page 2, and `gridd` is restarted
- **WHEN** the user navigates to `/tab_7kf3m9x2qp4d` (or opens its canonical HTTPS URL from Host A)
- **THEN** Grid focuses Page 2 and the Pane containing `tab_7kf3m9x2qp4d` while keeping Host A's layout preserved
- **WHEN** `tab_7kf3m9x2qp4d` is closed/retired or does not exist on that host, or the host is offline
- **THEN** Grid renders an explicit visible error state naming the missing/retired Tab or offline host and does NOT silently focus another Tab or host.

### CLI Canonical URL & Bare Tab ID Resolution

#### R7: CLI Canonical Tab URL & Bare ID Resolution
CLI Tab commands (`grid grid resolve`, `grid grid tab *`, `grid mux *`, `grid tab url`) SHALL accept both exact canonical HTTPS Tab URLs (`https://<registered-fqdn>[:port]/tab_<12>`) and bare `tab_<12>` IDs (with unambiguous host context via `--host`, `default_host`, or local daemon). For canonical HTTPS URLs, the CLI MUST match the origin strictly against registered hosts in `hosts.yaml` (`url` or `canonical_url`) or an explicitly verified matching local daemon `canonical_origin` (only when `--host` does not conflict), MUST fail visibly with non-zero exit on unregistered origins, conflicting `--host`, offline hosts, invalid/non-canonical URLs (including `grid://`), and missing/retired Tabs, and MUST NEVER silently fall back to an unrelated active/default host. `grid tab url` SHALL output the canonical `https://<fqdn>[:port]/tab_<12>` address for Grid Pages Tabs when a registered HTTPS origin exists, or bare `tab_<12>` when none exists (never legacy `/workspace/...` or `grid://`).

- **GIVEN** `hosts.yaml` registers `prod` (`https://prod.example.org`) and `default_host: local`
- **WHEN** running `grid grid resolve https://prod.example.org/tab_7kf3m9x2qp4d --json`
- **THEN** the CLI targets `prod` and returns the resolved Tab metadata (identical before and after a Tab move or `gridd` restart)
- **WHEN** running `grid grid resolve https://unknown.example.org/tab_7kf3m9x2qp4d`
- **THEN** the CLI exits non-zero with a clear unregistered-origin error without calling `local`
- **WHEN** running `grid grid resolve tab_7kf3m9x2qp4d --host prod`
- **THEN** the bare Tab ID resolves unambiguously against `prod`.

### Legacy View & Navigation Retirement

#### R8: Retire Remaining HexoKit/tmux-Only Views, Boards, Quake Drawer & Obsolete Server/Window Navigation
The frontend SHALL remove:
1. The Quake drawer (`quake-terminal.tsx`, `quake-launcher.tsx`, `lib/quake-terminal.ts`, `lib/palette/quake-terminal.ts`, `QuakeTerminalMenuRow`, `<QuakeTerminal />`, `<QuakeTerminalTongue />`, `QuakeLauncherFocusCapture`, `"quake-terminal"` / `⌘J` keybinding, CSS, and tests).
2. Remaining Boards references and obsolete `/<server>/<window>` navigation code (`Board: <board>` / `tmux Server: <server>` / tmux window-rename branches in `top-bar.tsx`, `top-bar-overflow-menu.tsx`, legacy `windowIdToUrlSegment` / `urlSegmentToWindowId` / retired `?view`/`?panel`/`?layout`/`?from` search params in `router-url.ts`).
3. Unreferenced dead HexoKit/tmux-only UI views and components (verified via import audit: e.g., `terminal-client.tsx`, `minimal-terminal.tsx`, `terminal-activity-tabs.tsx`, `terminal-link-bar.tsx`, `status-bar.tsx`, `status-bar-fold.ts`, `use-status-bar-expanded.ts`, `needs-you-band.tsx`, `server-watched-zone/`, `watched-table.tsx`, `watched-tasks.tsx`, `tab-launcher-overlay.tsx`, `tab-launcher.ts`, `workspace-launcher-overlay.tsx`, `workspace-launcher.ts`, `new-sheet.tsx`, `new-sheet-host.tsx`, `new-split-button.tsx`, `create-workspace-dialog.tsx`, `sidebar/row-flyout-card.tsx`, `lib/relay-mux.ts`, plus obsolete E2E specs for retired views) while keeping all active Grid Pages views (`GridV2ShellEntry`, `HostOverviewPage`, `PlanPage`, `SettingsDialog`, `CodeSurface`, `GuiSurface`, `<GridTerminal>`, `ComposeStrip`) compiling and passing tests cleanly.

- **GIVEN** the production React bundle and route tree
- **WHEN** inspecting routes, top bar, command palette, keybindings, and component tree
- **THEN** no Quake drawer, Board route/heading, tmux server/window switcher, or dead HexoKit/tmux-only view remains mounted or reachable, and `pnpm exec tsc --noEmit` + `just test-frontend` pass with zero broken imports.

### Documentation & End-to-End Verification

#### R9: Documentation, Design Examples & CLI Link Examples
Affected documentation, CLI skill sources (`app/backend/cmd/grid/skill/{address,tutorial,skill}.md` and byte-identical `docs/site/skill/*`), specs (`docs/specs/grid-pages/index.md`, `api-v2.md`, `surface-layout.md`), design examples (`docs/specs/grid-pages/design-study.html` / `mock.html` where link examples appear), and `fab/project/context.md` SHALL be updated to show canonical `https://<fqdn>[:port]/tab_<12>` links, `grid://open?url=...` browser handoff, and the retired status of Quake/Boards/legacy `/<server>/<window>` navigation.

- **GIVEN** `app/backend/cmd/grid/skill/` and `docs/site/skill/`
- **WHEN** running `just test-backend` (including CLI skill sync tests) and reading `grid skill address` / `grid skill tutorial`
- **THEN** all link examples use canonical `https://<fqdn>[:port]/tab_<12>` (or bare `tab_<12>`), zero examples advertise `grid://` as a shareable URL or instruct users to open the retired Quake drawer (`⌘J`), and embedded/site skill files match byte-for-byte.

#### R10: Comprehensive Backend, Desktop, Frontend, Playwright & Demo Verification
Automated test suites SHALL verify route parsing, CLI resolution, `gridd` browser handoff (including blocked/declined auto-launch and missing Grid.app), Electron `grid://open` handoff (including arbitrary redirect rejection, auth retention, and unregistered origins), cross-host navigation preserving previous host layout, missing/retired Tabs, invalid paths, unregistered origins, and exact URL survival after a same-host Tab move and a `gridd` restart — via Go tests, desktop Node unit tests, frontend Vitest tests, Playwright web/headless-handoff/desktop E2E specs (with Constitution Test Intent Comments), and `just demo` PR evidence specs.

- **GIVEN** the isolated test rig (`just test-backend`, `just test-frontend`, desktop tests, `just test-e2e`, `just demo`)
- **WHEN** running the new and updated suites
- **THEN** all scenarios in R1–R9 pass deterministically with zero timeouts or live-server interference.

### Non-Goals

- Implementing Apple Universal Links / AASA domain association or a hosted public redirect/shortener service — explicitly excluded by SHL-187 and SHL-161.
- Serving the full React desktop SPA from headless `gridd` — `gridd` serves only the minimal self-contained browser handoff HTML on `GET /tab_<12>`.
- Removing backend optional tmux/CLI subcommands (`grid tab`, `grid mux` tmux mode) that still serve optional tmux sibling sessions per Constitution II/VI — this change retires legacy **UI** views and updates CLI canonical Grid Pages link handling.

### Design Decisions

#### Trusted-Origin-Only `grid://open` Handoff HTML in Headless `gridd`
**Decision**: Mount `handleTabHandoff` in `app/backend/api/tab_handoff.go` on headless `gridd` (`ServerModeHeadless`) for exact `GET /tab_<12>` paths, building `grid://open?url=<percent-encoded-canonical-HTTPS-URL>` solely from the server's validated `CanonicalOrigin` and the validated `tab_<12>` segment, rejecting any query parameters (`400`), failing closed when no registered HTTPS origin exists, omitting private Tab metadata, and keeping both **Open in Grid** and **Download Grid** visible if auto-launch is blocked/declined.
**Why**: Browser navigations do not carry `GRID_API_TOKEN` headers, untrusted `Host` / `X-Forwarded-Host` / query params could otherwise forge open-redirect payloads, and keeping private Tab metadata out of unauthenticated HTML preserves normal Electron authentication and authorization.
**Rejected**: Serving the full SPA from `gridd` (couples UI deploys to every VM), building `grid://open` from `r.Host` (host-header redirect injection), or auto-redirecting with `302 Location: grid://...` (leaves users without Grid.app or with blocked protocol prompts stranded on a blank error page with no Download Grid link).
*Introduced by*: 261231-zt4b-https-tab-links-handoff-cleanup

#### Structured Discriminated Deep-Link Resolution in Electron
**Decision**: Return a discriminated result (`ok` vs `invalid_url` / `unregistered_origin` / `unrelated_route`) from `app/desktop/src/deep-link.ts` and forward `deeplink:error` IPC notifications to the renderer when a `grid://open` handoff fails revalidation or targets an unregistered origin, while leaving unrelated routes and external `/tab_<12>` sites alone.
**Why**: Silently returning `false` leaves users with zero feedback when a host is unregistered or a link is invalid, whereas falling back to the active host violates SHL-187's strict non-fallback rule.
**Rejected**: Boolean `resolveDeepLink` return (cannot distinguish external links to open in browser from rejected `grid://open` errors) or silently falling back to the active host.
*Introduced by*: 261231-zt4b-https-tab-links-handoff-cleanup

### Deprecated Requirements

#### Quake Operator Drawer (`⌘J`)
**Reason**: Superseded by Grid Pages Tabs, Plan Operator bindings, and Page-level `ComposeStrip` (SHL-187 / SHL-161 / SHL-199).
**Migration**: Open or switch to an Operator terminal Tab via the multi-host Page sidebar or canonical Tab URL.

#### Legacy `/<server>/<window>` & Board Navigation in Grid.app UI
**Reason**: Retired by Grid Pages single Workspace-per-host model and canonical `/tab_<12>` routing (SHL-187 / SHL-206).
**Migration**: Use canonical `https://<registered-fqdn>[:port]/tab_<12>` URLs or bare `tab_<12>` IDs.

## Tasks

### Phase 1: Setup & Shared Canonical Route Contract

- [x] T001 Audit and align shared canonical Tab URL parsing/validation across `app/backend/internal/gridv2/address.go`, `app/desktop/src/grid-v2-contract.ts`, and `app/frontend/src/types/grid-v2.ts` (including nondefault ports, full Tailscale FQDNs, strict rejection of `/_grid/`, short names, query/fragment, IP literals, and `grid://` as shareable URL), adding/updating unit tests against `configs/fixtures/grid-v2/addresses.json` <!-- R1 -->

### Phase 2: Core Implementation

- [x] T002 Implement headless `gridd` browser-to-desktop launch HTML handler in `app/backend/api/tab_handoff.go` and wire it in `app/backend/api/router.go` / `app/backend/api/spa.go` (strict `IsCanonicalTabPath`, trusted `CanonicalOrigin`, `grid://open?url=<encoded>` + **Download Grid**, non-destructive auto-launch keeping both buttons visible, strict CSP/security headers, query/redirect rejection, fail-closed when no HTTPS origin is configured), with comprehensive tests in `app/backend/api/tab_handoff_test.go` <!-- R3, R4 -->
- [x] T003 [P] Update Electron deep-link and window-open revalidation in `app/desktop/src/deep-link.ts`, `app/desktop/src/window-open.ts`, `app/desktop/src/main.ts`, and `app/desktop/src/preload.ts` to strictly validate `https://<fqdn>[:port]/tab_<12>` and `grid://open?url=...`, reject arbitrary redirect targets, match registered hosts without active-host fallback, isolate external `/tab_<12>` URLs, emit visible `deeplink:error` IPC diagnostics, and preserve outgoing host layout & normal auth/authz, updating `app/desktop/src/deep-link.test.ts` and `app/desktop/src/window-open.test.ts` <!-- R1, R2, R5 -->
- [x] T004 [P] Harden CLI canonical Tab URL and bare `tab_<12>` resolution in `app/backend/cmd/grid/grid.go`, `app/backend/cmd/grid/mux_grid.go`, and `app/backend/cmd/grid/tab_url.go` (strict `hosts.yaml` origin matching with zero fallback to unrelated default/active host, explicit rejection of unregistered origins, invalid URLs, `grid://`, and conflicting `--host`, canonical `https://<fqdn>[:port]/tab_<12>` or bare `tab_<12>` output in `grid tab url`), with unit/integration tests in `app/backend/cmd/grid/grid_test.go`, `app/backend/cmd/grid/mux_grid_test.go`, and `app/backend/cmd/grid/tab_url_test.go` <!-- R1, R2, R7 -->
- [x] T005 Add canonical `/tab_<12>` route in `app/frontend/src/router.tsx` (strictly matching `^/tab_[0-9a-hjkmnp-tv-z]{12}$` → `GridV2ShellEntry`, routing invalid `/tab_*`, `/_grid/*`, `/<server>/<window>`, `/board/*` to `NotFoundPage`) and wire Tab resolution, Page/Pane focus, cross-host switch preserving previous host layout, move/restart survival, `deeplink:error` IPC listener, and visible non-fallback error states (missing/retired Tab, offline host, unregistered origin) in `app/frontend/src/components/grid/v2/grid-v2-entry.tsx`, `app/frontend/src/contexts/grid-v2-workspace-context.tsx`, and `app/frontend/src/lib/shell.ts`, with Vitest unit tests <!-- R1, R2, R5, R6 -->
- [x] T006 Update in-app link classification and Command Palette paste-jump in `app/frontend/src/app.tsx`, `app/frontend/src/lib/tab-ref.ts`, `app/frontend/src/lib/terminal-links.ts`, and `app/frontend/src/lib/palette/tab-link.ts` to recognize canonical `https://<fqdn>[:port]/tab_<12>` and bare `tab_<12>` (with unambiguous host context), never infer host from active host on HTTPS URLs, leave external URLs alone, fail visibly on unregistered origins, and never expose `grid://` as a shareable link, updating corresponding Vitest tests <!-- R1, R2, R6 -->

### Phase 3: Legacy View Removal & Integration

- [x] T007 Remove the Quake drawer (`app/frontend/src/components/quake-terminal.tsx`, `quake-launcher.tsx`, `app/frontend/src/lib/quake-terminal.ts`, `app/frontend/src/lib/palette/quake-terminal.ts`, their test files, `QuakeTerminalMenuRow` in `top-bar-overflow-menu.tsx`, `<QuakeTerminal />` / `<QuakeTerminalTongue />` in `app.tsx`, `QuakeLauncher` in `top-bar.tsx`, `"quake-terminal"` keybinding in `lib/keybindings.ts` and `settings-shortcuts-panel.tsx`, and unused quake CSS rules in `globals.css`) <!-- R8 --> <!-- rework: fix plan-clear-queue Discuss with Operator event race on mount, remove unused resetOperatorComposeFlags, and address low-effort should-fix findings -->
- [x] T008 Remove remaining Boards references, obsolete `/<server>/<window>` navigation, and dead HexoKit/tmux-only UI views after an import audit across `app/frontend/src/` (`top-bar.tsx`, `top-bar-overflow-menu.tsx`, `lib/router-url.ts`, and unreferenced legacy components/libs/tests such as `terminal-client.tsx`, `minimal-terminal.tsx`, `terminal-activity-tabs.tsx`, `terminal-link-bar.tsx`, `status-bar.tsx`, `status-bar-fold.ts`, `use-status-bar-expanded.ts`, `needs-you-band.tsx`, `server-watched-zone/`, `watched-table.tsx`, `watched-tasks.tsx`, `tab-launcher-overlay.tsx`, `workspace-launcher-overlay.tsx`, `new-sheet*`, `new-split-button.tsx`, `create-workspace-dialog.tsx`, `sidebar/row-flyout-card.tsx`, `lib/relay-mux.ts`, and obsolete E2E specs for removed views), keeping active Grid Pages routes and `tsc --noEmit` + `just test-frontend` green <!-- R8 -->
- [x] T009 Add Playwright web & headless-handoff E2E tests in `app/frontend/tests/e2e/grid-v2-tab-links.spec.ts` (with Constitution Test Intent Comments) covering: headless `gridd` `GET /tab_<12>` launch page (including blocked/declined auto-launch and missing Grid.app keeping **Open in Grid** + **Download Grid** clickable, invalid paths 404), SPA `/tab_<12>` focus, cross-host navigation preserving previous host layout, missing/retired Tab visible failure, offline host visible failure, unregistered origin visible failure, invalid paths → Not Found, and verifying the exact same canonical URL works after a same-host Tab move and after a `gridd` restart <!-- R3, R4, R6, R10 -->
- [x] T010 [P] Add Playwright desktop shell E2E tests in `app/desktop/tests/e2e/tab-link-handoff.spec.ts` (with Constitution Test Intent Comments) covering `grid://open?url=...` revalidation, cross-host navigation preserving previous host layout, normal auth/401 retention, arbitrary redirect rejection, and visible error on unregistered origins without active-host fallback <!-- R5, R10 -->

### Phase 4: Polish, Documentation & PR Evidence Demos

- [x] T011 Update documentation, design examples, and CLI skill/link examples in `app/backend/cmd/grid/skill/{address,tutorial,skill}.md`, `docs/site/skill/{address,tutorial,skill}.md` (kept byte-identical), `docs/specs/grid-pages/{index,api-v2}.md`, `docs/specs/grid-pages/{design-study,mock}.html` (where link examples appear), and `fab/project/context.md` <!-- R9 -->
- [x] T012 Add `just demo` PR-evidence specs (`app/frontend/tests/demo/grid-v2-tab-links.demo.ts`, `app/desktop/tests/demo/grid-v2-tab-links.demo.ts`, and `app/backend/tests/demo/grid-v2-tab-links.demo` if CLI output changed) and run full verification (`just lint`, `just test-backend`, `just test-frontend`, desktop unit tests, targeted Playwright E2E, `just build`) to confirm everything passes cleanly <!-- R10 -->

## Execution Order

- T001 precedes T002, T003, T004, T005, and T006 so every layer uses the same canonical URL grammar.
- T002, T003, and T004 are independent across backend API, Electron desktop, and CLI and may run in parallel.
- T005 precedes T006 so the `/tab_<12>` route and `GridV2ShellEntry` resolution exist before wiring terminal link clicks and Command Palette paste-jump.
- T007 and T008 run after T005–T006 so legacy view cleanup does not interfere with new routing integration, and T008 runs after T007's Quake removal so dead-import auditing sees the final graph.
- T009 and T010 run after T002–T008 are complete; T011–T012 run last as polish and final qualification.

## Acceptance

### Functional Completeness

- [x] A-001 R1: Canonical URLs of the exact form `https://<registered-fqdn>[:port]/tab_<12>` (12 lowercase Crockford Base32 chars, full Tailscale DNS names, nondefault port preserved, `:443` omitted) parse identically in backend, desktop, frontend, and CLI, while short names, `/_grid/`, central domains, extra segments, query/fragment, IP literals, non-HTTPS, and legacy/internal IDs are rejected, and `grid://` is never exposed as a shareable address
- [x] A-002 R2: Canonical HTTPS URLs resolve strictly against registered host origins without ever inferring target host from the viewer's active host or CLI default host; bare `tab_<12>` remains usable with an unambiguous host context; external sites and unrelated routes are left alone with zero Grid privileges
- [x] A-003 R3: Headless `gridd` serves minimal self-contained HTML on exact `GET /tab_<12>` with security headers and zero SPA bundle, public link service, or Apple domain association dependency, leaving invalid paths (`404`) and unrelated routes untouched
- [x] A-004 R4: Headless `gridd` builds **Open in Grid** (`grid://open?url=<percent-encoded-canonical-HTTPS-URL>`) solely from the server's trusted `CanonicalOrigin` and validated `tab_<12>`, offers **Download Grid** (`https://github.com/shllai/grid/releases/latest`), keeps both actions visibly clickable when auto-launch is blocked/declined or Grid.app is missing, rejects arbitrary redirect/query params, and fails closed without a registered HTTPS origin
- [x] A-005 R5: Electron revalidates `grid://open?url=...` and in-app canonical Tab URLs strictly, switches to registered hosts while preserving outgoing host layout and normal authentication/authorization, isolates external `/tab_<12>` URLs, and surfaces visible errors for unregistered origins or invalid targets without fallback
- [x] A-006 R6: Frontend `/tab_<12>` route resolves the Tab on the target host and focuses its current Page and Pane, survives same-host moves and `gridd` restarts with the exact same URL, renders `NotFoundPage` on invalid paths, and fails visibly without fallback on missing/retired Tabs, offline hosts, or unregistered origins
- [x] A-007 R7: CLI (`grid grid resolve`, `grid grid tab *`, `grid mux *`, `grid tab url`) resolves canonical HTTPS Tab URLs via exact registered host matching and bare `tab_<12>` via unambiguous host context, fails visibly on unregistered origins / invalid URLs / conflicting `--host` / missing Tabs, and never emits legacy `/workspace/...` or `grid://` for Grid Pages Tabs
- [x] A-008 R8: Quake drawer, Boards references, obsolete `/<server>/<window>` navigation, and dead HexoKit/tmux-only UI views are completely removed while active Grid Pages routes (`GridV2ShellEntry`, `HostOverviewPage`, `PlanPage`, `SettingsDialog`, `CodeSurface`, `GuiSurface`, `<GridTerminal>`, `ComposeStrip`) build and pass tests
- [x] A-009 R9: Affected docs, design examples, and CLI skill/link examples (`cmd/grid/skill/*`, `docs/site/skill/*`, `docs/specs/grid-pages/*`, `fab/project/context.md`) reflect canonical Tab links, browser handoff, and legacy removal, with embedded and site skill files synced

### Behavioral Correctness

- [x] A-010 R2: Navigating across hosts via canonical HTTPS Tab URL preserves the outgoing host's Page/Pane layout and selection untouched
- [x] A-011 R6: Moving a Tab to another Page on the same host or restarting `gridd` preserves the exact canonical HTTPS URL and focuses the Tab in its updated Page and Pane
- [x] A-012 R5: Opening a canonical URL for a host requiring `GRID_API_TOKEN` retains normal `401` authentication flow in Electron without bypassing authorization

### Removal Verification

- [x] A-013 R8: Zero references to `QuakeTerminal`, `QuakeLauncher`, `quake-terminal`, `⌘J` quake shortcut, `Board: <board>`, `tmux Server: <server>`, or removed legacy HexoKit/tmux-only view components remain in `app/frontend/src/`
- [x] A-014 R8: Legacy routes (`/<server>/<window>`, `/board/<name>`, `/_grid/tab_<12>`) render `NotFoundPage` in SPA and `404` in headless `gridd`

### Scenario Coverage

- [x] A-015 R10: Backend Go tests pass for `gridd` tab handoff (`api/tab_handoff_test.go`) and CLI resolution (`cmd/grid/grid_test.go`, `tab_url_test.go`, `mux_grid_test.go`)
- [x] A-016 R10: Desktop Node unit tests pass for `deep-link.test.ts`, `window-open.test.ts`, and `grid-v2-bridge.test.ts`
- [x] A-017 R10: Frontend Vitest unit tests pass with `tsc --noEmit` clean
- [x] A-018 R10: Playwright web + headless-handoff E2E (`grid-v2-tab-links.spec.ts`) and desktop shell E2E (`tab-link-handoff.spec.ts`) pass with Constitution Test Intent Comments, covering blocked launch, missing app, cross-host navigation, missing Tabs, invalid paths, unregistered origins, and move/restart URL survival

### Edge Cases & Error Handling

- [x] A-019 R4: Spoofed `Host` / `X-Forwarded-Host` headers and arbitrary query parameters (`?redirect=`, `?url=`) on `GET /tab_<12>` cannot alter the `grid://open?url=...` href or cause open redirects
- [x] A-020 R5: Malformed `grid://open` URLs (`javascript:`, `file:`, `http://`, extra query params, path traversal, unregistered origin) fail visibly in Electron without navigating to external origins or falling back to the active host
- [x] A-021 R6: Durably retired Tab IDs (`404` with `retired: true`), unknown Tab IDs, and offline hosts produce distinct visible errors without substituting another Tab or host

### Security

- [x] A-022 R3: Headless `gridd` handoff HTML sets strict CSP, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `Cache-Control: no-store`, and exposes zero private Tab/engine/terminal metadata to unauthenticated browser requests
- [x] A-023 R2: Arbitrary external websites with a `/tab_<12>` path receive zero Grid shell privileges or privileged IPC

### Code Quality

- [x] A-024 Pattern consistency: New Go, Electron TypeScript, and React code follows surrounding naming, typed error handling, and structure patterns (`exec.CommandContext` timeouts, strict type narrowing over `as` casts, no magic strings)
- [x] A-025 No unnecessary duplication: Shared canonical URL validation (`internal/gridv2`, `desktop/src/grid-v2-contract.ts`, `frontend/src/types/grid-v2.ts`) is reused across every layer rather than duplicated with ad-hoc regexes
- [x] A-026 Constitution & lint compliance: `just lint` passes cleanly, all new Playwright `test()` blocks carry Constitution Test Intent Comments, and no comment narration or forbidden patterns are introduced

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/frontend/src/lib/viewer-prefs-cache.ts:20-21,144-158` (`QUAKE_OPACITY_KEY`, `LEGACY_QUAKE_OPACITY_KEY`, `readCachedQuakeOpacity`, `writeCachedQuakeOpacity`) and `quakeOpacity` handling in `viewer-prefs.ts` / `viewer-prefs-store.ts` — no UI consumer remains after removing `QuakeOpacityControl` from `settings-dialog.tsx`.
- `app/backend/cmd/grid/tab_url.go:379-409` (`parsed.Kind == tabaddr.RefURL && parsed.TabID != ""` branch in `runGridTabURLRef`) — shadowed by `isGridV2TabURLTarget` for `http(s)://.../tab_*` URLs and emits legacy `/workspace/...` URLs.

## Deferred Findings

- should-fix — `app/frontend/src/lib/viewer-prefs-cache.ts:20-21,144-158` (and `viewer-prefs.ts`, `viewer-prefs-store.ts`) — leftover `quakeOpacity` preference persistence has no remaining UI consumer after removing `QuakeOpacityControl`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Mount `gridd` browser handoff HTML strictly in `ServerModeHeadless` on `GET /tab_<12>` while keeping `ServerModeTransition` (`grid serve`) serving the SPA on `/tab_<12>` | Matches `docs/specs/client-server.md` and allows Playwright to test both the SPA `/tab_<12>` route on `grid serve` and the headless `gridd` HTML launch page directly | S:85 R:85 A:88 D:82 |
| 2 | Certain | Reject any query string on headless `gridd` `GET /tab_<12>` (`400 Bad Request`) and build `grid://open?url=...` strictly from `CanonicalOrigin` + validated `tab_<12>` | Eliminates open-redirect and query-injection vectors per SHL-187 ("Reject arbitrary redirect targets") | S:92 R:90 A:95 D:90 |
| 3 | Confident | Perform an import-verified removal of dead HexoKit/tmux-only UI views in T008 rather than blindly deleting files still imported by `PlanPage`, `HostOverviewPage`, `SettingsDialog`, or `GridV2ShellEntry` | Prevents breaking active pure-Grid routes while thoroughly retiring every Quake, Board, `/<server>/<window>`, and dead tmux-only UI component | S:80 R:78 A:82 D:78 |
| 4 | Certain | Surface rejected `grid://open` / unregistered-origin deep-link errors from Electron main process to the renderer via a dedicated `deeplink:error` IPC event on `window.gridShell` | Gives users immediate visible diagnostics inside Grid.app without falling back to the active host or showing native modal dialogs that block E2E automation | S:88 R:85 A:90 D:85 |

4 assumptions (3 certain, 1 confident, 0 tentative).
