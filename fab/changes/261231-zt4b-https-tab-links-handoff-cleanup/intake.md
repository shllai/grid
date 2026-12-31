# Intake: Self-Hosted HTTPS Tab Links, Grid.app Handoff, and Legacy View Removal

**Change**: 261231-zt4b-https-tab-links-handoff-cleanup
**Created**: 2026-12-31

## Origin

Initiated from Linear issue **SHL-187** (*Self-hosted HTTPS Tab links, Grid.app handoff and legacy view removal*) in the **Grid Pages** plan (`960a9fcf1722`), implementing the **SHL-161** canonical Tab URL decision using **SHL-198**'s shared public IDs (`host_<12>`, `pg_<12>`, `tab_<12>`) and canonical URL contract (`gridv2.FormatTabAddress` / `gridv2.ParseCanonicalTabURL`), building directly on **SHL-206** (API v2 cutover), **SHL-199** (Pane Tab Bar, Copy Tab ID/Link), and **SHL-200** (Multi-host Page sidebar, cross-host switching, footer).

> Implement the SHL-161 decision from 2026-12-31. Use SHL-198's shared ID and canonical URL format.
>
> **Routing**: Recognize exactly `https://<registered-fqdn>[:port]/tab_<id>` with 12 lowercase Crockford Base32 characters after `tab_`. Example `https://grid.example.org/tab_7kf3m9x2qp4d`. Use the registered HTTPS origin, including a nondefault port where configured. For Tailscale use the full DNS name. No short-name expansion, central domain or `/_grid/` route. Never infer the target from the viewer's active host. Resolve the origin against the registry and the Tab within that host. Focus its current Page and Pane, preserving the previous host's layout. Missing Tabs, unregistered origins and offline hosts must fail visibly without fallback. Leave unrelated routes and external sites alone. Support the canonical address in Grid.app and CLI resolution. Keep bare Tab IDs usable with an unambiguous host context. Do not expose the launcher scheme as a second shareable address.
>
> **Browser to desktop**: Serve minimal HTML directly from gridd on the Tab path. Offer **Open in Grid** using the existing `grid://open?url=<percent-encoded-canonical-HTTPS-URL>` handler and **Download Grid** for users without Grid.app. Keep both actions available if automatic launch is blocked or declined. Do not require a full hosted UI, public link service or Apple domain association. Build the launch target from the trusted origin and validated Tab ID. Revalidate in Electron and retain normal authentication and authorization. Reject arbitrary redirect targets.
>
> **Existing scope and verification**: Retire remaining HexoKit/tmux-only views, Boards, Quake drawer and obsolete server/window navigation. Update affected documentation, design examples and CLI link examples. Cover route parsing, CLI, browser and desktop handoff, including blocked launch, missing app, cross-host navigation, missing Tabs, invalid paths and unregistered origins. Use backend and frontend tests and Playwright. Verify the same URL after a move or restart.

## Why

1. **Pain point**: Grid Pages API v2, Copy Tab ID/Link (SHL-199), and multi-host Page switching (SHL-200) are already live, yet opening a shared canonical HTTPS Tab URL (`https://<fqdn>[:port]/tab_<12>`) does not work end-to-end:
   - Headless `gridd` currently returns `404 headless_server` JSON on `GET /tab_<12>` instead of a browser-to-desktop launch page.
   - Electron (`app/desktop/src/deep-link.ts`, `window-open.ts`, `main.ts`) still parses legacy `<origin>/{server}/{window}` and `/workspace/...` routes, does not recognize `/tab_<12>`, does not strictly reject non-canonical `grid://open?url=...` targets, and silently drops unregistered-origin deep links instead of surfacing visible errors.
   - The React SPA (`app/frontend/src/router.tsx`, `grid-v2-entry.tsx`, `app.tsx`, `lib/tab-ref.ts`, `lib/terminal-links.ts`, `lib/palette/tab-link.ts`) has no `/tab_<12>` route, still routes clicked/pasted links through legacy `/workspace/$workspace/$tab` or tmux `{server}/{N}` parsers, and still ships retired HexoKit/tmux-only UI views, the Quake drawer (`QuakeTerminal`, `QuakeLauncher`, `⌘J`), Boards references, and obsolete server/window top-bar/navigation code.
   - CLI link helpers (`grid tab url`, `grid grid resolve`, `grid mux`, `grid skill address`, `docs/site/skill/`) still mix legacy `/<server>/<N>` or `/workspace/<ws>/<tab>` URL shapes and Quake/Board documentation.
2. **Consequence of inaction**: Shared Tab links copied from Grid.app cannot be opened in a browser, cannot hand off into Grid.app, cannot jump cleanly across hosts without risking wrong-host fallback, and leave dead HexoKit/tmux/Board/Quake UI surface and stale docs contradicting the Grid Pages specs.
3. **Why this approach**: Self-hosted canonical HTTPS URLs (`https://<registered-fqdn>[:port]/tab_<12>`) avoid any central link shortener/relay, require no hosted desktop SPA bundle on headless `gridd`, require no Apple domain association, keep one canonical shareable address (with `grid://open?url=...` strictly as an internal OS launcher handoff built from the trusted origin and validated Tab ID), and preserve normal Electron authentication/authorization and multi-host layout isolation.

## What Changes

### 1. Canonical Tab URL Grammar & Shared Route Matching

Enforce one exact grammar across Go (`internal/gridv2`), Electron (`app/desktop/src/grid-v2-contract.ts`, `deep-link.ts`, `window-open.ts`), and React (`app/frontend/src/types/grid-v2.ts`, `router.tsx`, `lib/tab-ref.ts`, `lib/terminal-links.ts`, `lib/palette/tab-link.ts`), verified against `configs/fixtures/grid-v2/addresses.json`:

- **Exact canonical URL**: `https://<registered-fqdn>[:port]/tab_<12>`
  - Scheme: lowercase `https` only.
  - Host: valid lowercase DNS FQDN (at least two RFC 1123 labels, non-numeric TLD; Tailscale uses the full `*.ts.net` DNS name). No IPv4/IPv6 literals, no single-label short names, no local aliases, no short-name expansion.
  - Port: optional nondefault port `1..65535` (default `:443` omitted).
  - Path: single segment `^/tab_[0123456789abcdefghjkmnpqrstvwxyz]{12}$` (12 lowercase Crockford Base32 chars).
  - Forbidden: `/_grid/` prefix, extra path segments, trailing slash, query string, fragment, userinfo, whitespace/control chars, legacy `ws_`/`stk_`/`sfc_`/`res_`/`pane_` IDs, central relay/shortener domain.
- **Bare Tab IDs**: `tab_<12>` remains accepted wherever an unambiguous host context exists (CLI `--host` / `default_host` / local host, or in-app active host in Command Palette). For any canonical HTTPS URL, **never** infer the target host from the viewer's active host.
- **Launcher scheme isolation**: Never expose `grid://...` as a second shareable address in Copy Link, CLI output, or documentation examples; only `https://<fqdn>[:port]/tab_<12>` (or bare `tab_<12>` when no HTTPS origin is registered) is shared.

### 2. Headless `gridd` Browser-to-Desktop Launch Page (`app/backend/api/`)

Serve minimal standalone HTML directly from `gridd` on the exact canonical Tab path:

- **Route registration**: Mount a handler before the headless catch-all (in `app/backend/api/router.go` / `app/backend/api/tab_handoff.go`, active in `ServerModeHeadless` and reachable in tests):
  - Matches `GET /tab_<12>` strictly when `gridv2.IsCanonicalTabPath(r.URL.Path)` is true and `r.URL.RawQuery == ""` (or rejects arbitrary redirect/query parameters — see below). Invalid Tab paths (e.g., `/tab_short`, `/tab_INVALID12345`, `/tab_7kf3m9x2qp4d/extra`, `/_grid/tab_7kf3m9x2qp4d`) MUST NOT serve the handoff page and continue returning normal `404` (`headless_server`) without touching unrelated routes (`/api/*`, `/code/*`, `/present/*`, `/files/*`, `/proxy/*`, `/ws/*`, `/mcp`).
  - In `ServerModeTransition` (`grid serve` dev/Playwright mode), `GET /tab_<12>` continues serving the React SPA so browser-hosted SPA routing and Playwright tests work normally, while headless `gridd` serves the minimal launch HTML directly (and an explicit handler/mode test exercises the headless `gridd` route end-to-end).
- **Trusted origin & launch target construction**:
  - Obtain the server's trusted registered HTTPS FQDN origin from `s.CanonicalOrigin()` / `gridpages.Store` (`WorkspaceDoc.CanonicalOrigin`), validated with `gridv2.ValidateHTTPSFQDNOrigin`. Never construct the launch URL from untrusted `Host`, `X-Forwarded-Host`, `Referer`, or query parameters.
  - Validate the path segment with `gridv2.ValidateTabID`.
  - Construct:
    ```text
    canonicalURL = trustedOrigin + "/" + tabID
    launchHref   = "grid://open?url=" + url.QueryEscape(canonicalURL)
    downloadHref = "https://github.com/shllai/grid/releases/latest"
    ```
  - If the host has no valid registered HTTPS FQDN origin configured, fail closed (do not forge an origin or emit an untrusted `grid://` URL; return `404` or a minimal error HTML explaining that this host has no registered HTTPS origin).
- **HTML & security posture**:
  - Minimal self-contained HTML (no SPA bundle, no external JS/CSS fetches, no public link service, no Apple Universal Links / AASA requirement).
  - Security headers: `Content-Type: text/html; charset=utf-8`, `Cache-Control: no-store`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, strict `Content-Security-Policy`.
  - Does not require `GRID_API_TOKEN` on browser GET and does not leak private Tab title/contents/existence to unauthenticated browser requests — normal authentication and authorization remain enforced by Electron against `/api/*`.
  - Displays the canonical HTTPS URL (not the `grid://` URL as a shareable link), primary **Open in Grid** action (`href="grid://open?url=..."`), and secondary **Download Grid** action (`href="https://github.com/shllai/grid/releases/latest"`, plus install command hint).
  - Triggers a safe, non-destructive automatic launch attempt on page load (so browsers with Grid.app installed can prompt/open immediately) while **keeping both Open in Grid and Download Grid visibly rendered and clickable** if automatic launch is blocked, declined, or Grid.app is not installed (and without navigating the page away to a broken error screen).

### 3. Electron (`Grid.app`) Deep-Link Revalidation & Cross-Host Handoff (`app/desktop/src/`)

- **`app/desktop/src/deep-link.ts`**:
  - Replace legacy SPA route acceptance for Tab links with strict canonical Tab URL validation using `grid-v2-contract.ts` (`parseCanonicalTabUrl`, `isCanonicalTabPath`, `isValidTabId`):
    - Accept exact `https://<registered-fqdn>[:port]/tab_<12>`.
    - Accept `grid://open?url=<percent-encoded-canonical-HTTPS-URL>` ONLY when:
      - No unexpected extra/redirect query parameters (only `url`), no userinfo, no path traversal.
      - The decoded `url` passes `parseCanonicalTabUrl` strictly (`https://<fqdn>[:port]/tab_<12>`). Arbitrary redirect targets (`http://...`, `javascript:...`, `file://...`, external paths, `/_grid/...`, query/fragment injection, IP literals, short hostnames) are rejected fail-closed.
    - Match the parsed HTTPS origin strictly against registered hosts (`findHostByIdentity` checking normalized HTTPS `url` and `canonicalUrl` — never substituting the active host).
  - Return a discriminated result (`{ ok: true, hostId, route: "/tab_<12>", tabId, origin }` vs `{ ok: false, reason: "invalid_url" | "unregistered_origin" | "unrelated_route", origin?, rawUrl }`) so callers can distinguish:
    - Unrelated routes & external sites (leave alone — e.g., external sites open in system browser when clicked, never get Grid privileges even if their path is `/tab_<12>`).
    - Invalid Grid deep link or unregistered origin on `grid://open?url=...` (surface visible error in Grid.app without fallback to active host!).
- **`app/desktop/src/window-open.ts`**:
  - Update `parseCanonicalTabUrl` / `resolveHostTabDeeplink` to recognize canonical `https://<registered-fqdn>[:port]/tab_<12>` links instead of legacy `<origin>/{server}/{window}` links.
  - Leave unrelated routes on registered hosts and all external sites alone (an arbitrary external site with `/tab_<12>` gets no Grid privileges and opens externally).
- **`app/desktop/src/main.ts` & `preload.ts`**:
  - Wire `open-url`, `second-instance`, cold-start argv (`extractDeepLinkFromArgv`), and in-app link interception (`tryRouteCanonicalTabDeeplink`) to:
    1. Revalidate the canonical URL strictly in Electron main process.
    2. On `unregistered_origin` or invalid `grid://open` payload: focus the main window and emit a visible error notification/banner (via IPC event to the renderer, e.g. `deeplink:error` on `window.gridShell`) naming the rejected origin/reason — **never** fall back to the active host.
    3. On registered host match: switch to that host's view (preserving the previous host's layout and selection via per-host `WebContentsView` + `DesktopHostV2Registry`), navigate the target view to `/tab_<12>`, and retain normal authentication (`401` auth prompt), TLS/cert error handling, API v2 negotiation, and offline host error visibility.

### 4. Frontend Canonical `/tab_<12>` Routing & Tab Focus (`app/frontend/src/`)

- **Router (`app/frontend/src/router.tsx`)**:
  - Support exact canonical single-segment `/tab_<12>` navigation (e.g., a route matching `^/tab_[0123456789abcdefghjkmnpqrstvwxyz]{12}$` that mounts `GridV2ShellEntry` with `initialTabId={tabId}`, while any non-matching single-segment or multi-segment path like `/tab_bad`, `/tab_7kf3m9x2qp4d/extra`, `/_grid/tab_7kf3m9x2qp4d`, `/<server>/<window>`, `/board/<name>` renders `NotFoundPage` inside `AppLayout`).
  - Remove legacy `/grid*` redirects if no longer needed or verify pure Grid Pages route set (`/`, `/workspace`, `/tab_<12>`, `/plan/$id`, Not Found) per Constitution IV and SHL-187.
- **`GridV2ShellEntry` & `GridV2WorkspaceProvider` (`app/frontend/src/components/grid/v2/grid-v2-entry.tsx`, `app/frontend/src/contexts/grid-v2-workspace-context.tsx`)**:
  - When navigated to `/tab_<12>` (or given a cross-host canonical HTTPS URL in multi-host mode):
    - Resolve the target Tab on that host via `GET /api/grid/resolve?target=<tab_id>` (and workspace state).
    - Focus the Tab's **current** Page and Pane (`POST /api/grid/workspace/select` with `{ page_id, tab_id }`), ensuring that after a same-host Tab move or `gridd` restart the exact same canonical URL focuses the Tab's updated Page and Pane.
    - When switching from Host A to Host B via canonical URL, preserve Host A's Page/Pane layout and selection untouched.
    - Surface clear, visible, non-fallback error states (banner/panel with explicit diagnostic, zero silent substitution of another Tab/Page/host) for:
      - Missing or durably retired Tab (`404 not_found` / `retired: true`)
      - Offline / unreachable / auth-required / cert-error host
      - Unregistered origin (from Electron `deeplink:error` IPC or in-app paste/link resolution)
- **In-app link clicks & Command Palette paste-jump (`app/frontend/src/app.tsx`, `lib/tab-ref.ts`, `lib/terminal-links.ts`, `lib/palette/tab-link.ts`)**:
  - Recognize canonical `https://<registered-fqdn>[:port]/tab_<12>` and bare `tab_<12>` (when unambiguous host context is available).
  - For canonical HTTPS URLs: match origin strictly against registered hosts (self + registered remote hosts); if unregistered, fail visibly (toast/message) without inferring from active host (and for external non-Grid links, leave them alone to open externally).
  - For registered cross-host canonical URLs: switch to the target host preserving outgoing layout and focus `/tab_<12>`.
  - Never expose `grid://` in Copy Link, terminal link cards, or Command Palette actions.

### 5. CLI Canonical URL & Bare Tab ID Resolution (`app/backend/cmd/grid/`)

- Audit and harden `resolveTabTargetAndClient` (`app/backend/cmd/grid/grid.go`), `grid grid resolve`, `grid grid tab *`, `grid mux *` (`mux_grid.go`), and `grid tab url` (`tab_url.go`):
  - **Canonical HTTPS Tab URL (`https://<fqdn>[:port]/tab_<12>`)**:
    - Parse strictly with `gridv2.ParseCanonicalTabURL` (rejecting short names, `/_grid/`, query/fragment, IP literals, non-HTTPS, `grid://` launcher URLs).
    - Resolve origin strictly against registered hosts in `hosts.yaml` (matching normalized `url` or `canonical_url`) or the explicitly matched local daemon's registered `canonical_origin` (only when `--host` was not pointing elsewhere and the local daemon's `canonical_origin` matches — **never** silently falling back to an unrelated active/default host!).
    - Fail visibly (non-zero exit with clear error) for unregistered origins, conflicting `--host`, offline hosts, and missing/retired Tabs.
  - **Bare Tab ID (`tab_<12>`)**:
    - Keep usable with an unambiguous host context (`--host`, `default_host`, or local daemon); fail closed on ambiguous/unknown host or missing Tab.
  - **`grid tab url`**:
    - Emit canonical `https://<fqdn>[:port]/tab_<12>` for Grid Pages Tabs when the host has a registered HTTPS origin, or bare `tab_<12>` when no HTTPS origin is registered (never legacy `/workspace/<ws>/<tab>` or `grid://`).

### 6. Retire Legacy HexoKit/tmux-Only Views, Boards, Quake Drawer & Obsolete Server/Window Navigation

Remove retired UI views, dead navigation code, and legacy references while keeping active Grid Pages views (`GridV2ShellEntry`, `PlanPage`, `SettingsDialog`, `HostOverviewPage`, `CodeSurface`, `GuiSurface`, `<GridTerminal>`, `ComposeStrip`) intact:

- **Quake drawer removal**:
  - Delete `app/frontend/src/components/quake-terminal.tsx`, `quake-terminal.test.tsx`, `quake-launcher.tsx`, `quake-launcher.test.tsx`, `app/frontend/src/lib/quake-terminal.ts`, `quake-terminal.test.ts`, `app/frontend/src/lib/palette/quake-terminal.ts`, `quake-terminal.test.ts`.
  - Remove `<QuakeTerminal />`, `<QuakeTerminalTongue />`, `QuakeLauncher`, `QuakeLauncherFocusCapture`, `QuakeTerminalMenuRow`, `"quake-terminal"` keybinding (`⌘J` / `⇧Ctrl+J`), and related CSS/tests from `app.tsx`, `top-bar.tsx`, `top-bar-overflow-menu.tsx`, `keybindings.ts`, `globals.css`, and `settings-shortcuts-panel.tsx`.
- **Boards & obsolete `/<server>/<window>` navigation removal**:
  - Clean out legacy `Board: <board>`, `tmux Server: <server>`, and tmux `Tab: <window>` switcher/rename branches in `top-bar.tsx`, `top-bar-overflow-menu.tsx`, `useTopBarMode`, and `router-url.ts` (`windowIdToUrlSegment`, `urlSegmentToWindowId`, retired `?view`/`?panel`/`?layout`/`?from` search params).
  - Remove dead HexoKit/tmux-only UI components and helpers whose routes were retired (audit all imports before deleting; candidates include `terminal-client.tsx`, `minimal-terminal.tsx`, `terminal-activity-tabs.tsx`, `terminal-link-bar.tsx`, `terminal-link-card.tsx`, `status-bar.tsx`, `status-bar-fold.ts`, `use-status-bar-expanded.ts`, `needs-you-band.tsx`, `server-watched-zone/`, `watched-table.tsx`, `watched-tasks.tsx`, `tab-launcher-overlay.tsx`, `tab-launcher.ts`, `workspace-launcher-overlay.tsx`, `workspace-launcher.ts`, `new-sheet.tsx`, `new-sheet-host.tsx`, `new-split-button.tsx`, `create-workspace-dialog.tsx`, `sidebar/row-flyout-card.tsx`, `lib/relay-mux.ts` — retaining any piece still imported by `PlanPage`, `HostOverviewPage`, `SettingsDialog`, or `GridV2ShellEntry`).
  - Clean up legacy/obsolete E2E tests tied exclusively to removed views (e.g., `workspace-launcher.spec.ts` if targeting retired tmux workspace launcher) and ensure all remaining E2E and unit test suites pass cleanly.

### 7. Documentation, Design Examples & CLI Link Examples

Update docs, embedded skill topics, and examples to match SHL-187's canonical Tab link contract and removal of Quake/Boards/legacy server-window navigation:

- `app/backend/cmd/grid/skill/address.md`, `tutorial.md`, `skill.md` and mirrored `docs/site/skill/*` (synced byte-identically per CLI skill tests).
- `docs/specs/grid-pages/index.md` / `api-v2.md` / `docs/specs/surface-layout.md` / `docs/specs/architecture.md` (if any route/handoff details need alignment) and `docs/specs/grid-pages/design-study.html` / `mock.html` if link examples differ.
- `fab/project/context.md` (remove obsolete Board / tmux Server / Quake top-bar notes).
- Hydrate affected `docs/memory/` files during hydrate stage.

### 8. Automated Tests & Playwright Verification

- **Backend Go tests (`app/backend/`)**:
  - `api/tab_handoff_test.go`: `gridd` headless `GET /tab_<12>` returns minimal HTML with `grid://open?url=<percent-encoded-canonical-HTTPS-URL>` built from trusted `CanonicalOrigin` and validated `tab_<12>`, **Open in Grid** + **Download Grid**, strict CSP/security headers, rejects forged `Host`/`X-Forwarded-Host`/query redirect injection, fails closed without a registered HTTPS origin, returns 404 for invalid paths (`/_grid/...`, `/tab_bad`, `/tab_<12>/extra`), leaves unrelated routes untouched.
  - CLI tests (`cmd/grid/grid_test.go`, `tab_url_test.go`, `mux_grid_test.go`): canonical HTTPS URL resolution across registered hosts, bare `tab_<12>` with unambiguous host context, rejection of unregistered origins, wrong `--host`, offline hosts, missing/retired Tabs, non-canonical URLs, and `grid://` scheme; persistence of same canonical URL across Tab move and `gridd` restart.
- **Desktop Node tests (`app/desktop/src/`)**:
  - `deep-link.test.ts`, `window-open.test.ts`, `grid-v2-bridge.test.ts`: strict `https://<fqdn>[:port]/tab_<12>` and `grid://open?url=...` parsing & revalidation, arbitrary redirect rejection, unregistered origin rejection without active-host fallback, external site `/tab_<12>` isolation (no Grid privileges), cross-host resolution preserving outgoing host selection.
- **Frontend Vitest tests (`app/frontend/src/`)**:
  - Canonical `/tab_<12>` route parsing, invalid path rejection (`NotFoundPage`), `GridV2ShellEntry` Tab resolution/focusing, missing/retired Tab error state, offline host error state, unregistered origin error state, cross-host navigation preserving outgoing layout, terminal link & Command Palette paste-jump without active-host inference, absence of `grid://` in copy actions, and cleanup of removed legacy tests.
- **Playwright E2E (`app/frontend/tests/e2e/`, `app/desktop/tests/e2e/`) & `just demo` PR evidence**:
  - Browser handoff spec against headless `gridd` launch page: verifies **Open in Grid** (`grid://open?url=...`) and **Download Grid** remain visible and actionable when automatic launch is blocked/declined or Grid.app is missing, and invalid paths return 404.
  - Web SPA E2E spec: canonical `/tab_<12>` focus, cross-host navigation preserving previous host's layout, missing/retired Tab visible failure, offline host visible failure, unregistered origin visible failure, invalid paths (`/_grid/...`, `/tab_bad`, `/<server>/<window>`, `/board/...`) → Not Found, and verifying the **exact same canonical URL** focuses the Tab after a same-host move and after a `gridd` restart.
  - Desktop shell E2E (`app/desktop/tests/e2e/`): `grid://open?url=...` handoff revalidation, cross-host switch preserving previous host layout, normal auth/401 retention, and visible rejection of unregistered origins / arbitrary redirect targets.
  - `just demo` recordings (web desktop + mobile + desktop shell, plus CLI demo transcript if CLI output changes) per Constitution § PR Evidence.

## Affected Memory

- `grid/api-and-sockets`: (modify) Document headless `gridd` `GET /tab_<12>` browser-to-desktop launch page, trusted-origin `grid://open?url=...` construction, security headers, and fail-closed route boundaries.
- `grid/cli`: (modify) Document canonical HTTPS Tab URL (`https://<fqdn>[:port]/tab_<12>`) and bare `tab_<12>` CLI resolution rules, unregistered-origin fail-closed behavior, and updated `grid tab url` / skill examples.
- `grid/ui/routes-and-shell`: (modify) Document canonical `/tab_<12>` route, Tab resolution/focusing and visible error states, and removal of Quake drawer, Boards, obsolete `/<server>/<window>` navigation, and remaining HexoKit/tmux-only views.
- `grid/ui/desktop-shell`: (modify) Document strict `grid://open?url=...` and canonical HTTPS Tab URL revalidation, unregistered-origin visible error reporting without active-host fallback, external site `/tab_<12>` isolation, and cross-host handoff retaining normal auth/authz.
- `grid/ui/shortcuts`: (modify) Remove retired Quake drawer (`⌘J`) shortcut and palette entries.
- `grid/ui/workspace`: (modify) Document canonical URL Tab focus surviving same-host moves and `gridd` restarts, and explicit non-fallback error handling for missing/retired Tabs and offline hosts.

## Impact

- **Backend (`app/backend/`)**: `api/router.go`, `api/spa.go`, new `api/tab_handoff.go` + tests, `cmd/grid/grid.go`, `cmd/grid/tab_url.go`, `cmd/grid/mux_grid.go`, `cmd/grid/skill/{address,tutorial,skill}.md`, `internal/gridv2/address.go` (already has core validators; verify edge cases).
- **Desktop (`app/desktop/src/`)**: `deep-link.ts`, `window-open.ts`, `main.ts`, `preload.ts`, `grid-v2-bridge.ts`, plus unit & Playwright desktop E2E tests.
- **Frontend (`app/frontend/src/`)**: `router.tsx`, `app.tsx`, `components/grid/v2/grid-v2-entry.tsx`, `contexts/grid-v2-workspace-context.tsx`, `lib/tab-ref.ts`, `lib/terminal-links.ts`, `lib/palette/tab-link.ts`, `lib/router-url.ts`, `lib/keybindings.ts`, `components/top-bar.tsx`, `components/top-bar-overflow-menu.tsx`, removal of Quake drawer / Boards / dead HexoKit/tmux-only views, plus Vitest & Playwright E2E specs.
- **Docs & Demos**: `docs/site/skill/*`, `docs/specs/grid-pages/*`, `fab/project/context.md`, `app/frontend/tests/demo/`, `app/desktop/tests/demo/`, `app/backend/tests/demo/`.

## Open Questions

None — SHL-187's issue brief, SHL-161/SHL-198 specs (`docs/specs/grid-pages/index.md`, `api-v2.md`, `client-server.md`, `surface-layout.md`), and the live API v2 codebase define the complete contract.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Use `gridv2.ParseCanonicalTabURL`, `gridv2.IsCanonicalTabPath`, and `gridv2.FormatTabAddress` (`https://<fqdn>[:port]/tab_<12>`) as the single canonical URL grammar across backend, desktop, frontend, and CLI | Mandated by SHL-187 brief, SHL-198 fixtures (`configs/fixtures/grid-v2/addresses.json`), and `docs/specs/grid-pages/api-v2.md` | S:98 R:90 A:98 D:98 |
| 2 | Confident | Serve the minimal browser-to-desktop launch HTML on `GET /tab_<12>` in headless `gridd` (`ServerModeHeadless`), while letting `grid serve` (`ServerModeTransition`) serve the React SPA on `/tab_<12>` for browser dev/Playwright workflows | Aligns with `docs/specs/client-server.md` (headless `gridd` serves launch page; `grid serve` serves dev SPA) and keeps SPA Playwright tests working while backend/Playwright tests also exercise headless `gridd` directly | S:78 R:80 A:78 D:76 |
| 3 | Certain | Build `grid://open?url=<percent-encoded-canonical-HTTPS-URL>` strictly from the server's trusted `CanonicalOrigin` and validated `tab_<12>` (failing closed when no registered HTTPS origin exists), point **Download Grid** to `https://github.com/shllai/grid/releases/latest`, and omit private Tab metadata from the unauthenticated browser launch HTML | Matches SHL-187 security requirement ("Build the launch target from the trusted origin and validated Tab ID. Revalidate in Electron and retain normal authentication and authorization. Reject arbitrary redirect targets") and existing release URL in `app/desktop/src/update-check.ts` | S:88 R:88 A:92 D:85 |
| 4 | Certain | Revalidate `grid://open?url=...` and in-app canonical URLs strictly in Electron main process, resolve origin against registered hosts with zero active-host inference, preserve previous host's layout on cross-host switch, and surface visible errors for unregistered origins, offline hosts, and missing/retired Tabs | Explicitly required by SHL-187 brief and `docs/specs/grid-pages/index.md` § Opening a link | S:96 R:85 A:95 D:95 |
| 5 | Confident | Retire the Quake drawer (`QuakeTerminal`, `QuakeLauncher`, `⌘J`), Boards references, obsolete `/<server>/<window>` navigation, and dead HexoKit/tmux-only UI views via an import-verified cleanup while preserving active Grid Pages surfaces (`GridV2ShellEntry`, `HostOverviewPage`, `PlanPage`, `SettingsDialog`, `CodeSurface`, `GuiSurface`, `<GridTerminal>`, `ComposeStrip`) | Directly implements SHL-187 ("Retire remaining HexoKit/tmux-only views, Boards, Quake drawer and obsolete server/window navigation") while honoring Constitution IV's pure-Grid route set | S:76 R:72 A:78 D:74 |
| 6 | Certain | Keep bare `tab_<12>` usable in CLI and in-app commands when host context is unambiguous, require exact registered-host origin matching for canonical HTTPS URLs (no fallback to active/default host), and never expose `grid://` as a shareable address | Explicitly required by SHL-187 Routing section and consistent with `internal/gridclient/target.go` and `cmd/grid/grid.go` | S:90 R:85 A:90 D:88 |
| 7 | Certain | Verify end-to-end with Go backend/CLI tests, desktop Node unit tests, Vitest unit tests, Playwright web + headless-handoff + desktop E2E specs (covering blocked launch, missing app, cross-host navigation, missing Tabs, invalid paths, unregistered origins, and URL survival across move and `gridd` restart), and `just demo` PR evidence | Explicitly required by SHL-187 Verification section and Constitution § PR Evidence | S:95 R:90 A:95 D:95 |

7 assumptions (5 certain, 2 confident, 0 tentative, 0 unresolved).
