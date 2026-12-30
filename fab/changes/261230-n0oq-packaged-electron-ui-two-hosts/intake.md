# Intake: Connect Packaged Electron UI to Two Hosts

**Change**: 261230-n0oq-packaged-electron-ui-two-hosts
**Created**: 2026-12-30

## Origin

Initiated from Plan Machine issue **SHL-173** under Plan **Grid Client–Server Architecture (`70174c527c42`)** (`deliver`, `merge-auto`, base branch `main`), directly downstream of shipped **SHL-170** (PR #10 — headless `gridd`, `/api/health` negotiation, `X-Grid-Api-Version` fail-closed `426` guard, durable `host_<ULID>`).

> **Issue Brief: SHL-173 — D · Connect a packaged Electron UI to two hosts**
>
> **Outcome and acceptance checks:**
> First run the local React bundle offline, then connect to two isolated hosts. Package it in desktop CI. Route HTTP, state and terminal streams through host-scoped connections. Exercise guest isolation, bridge permissions, certificate and version failures, overlapping IDs, resize, ownership, resync and disconnect. Compare interactive latency with the existing viewer.
>
> **Implementation notes:**
> Start in `app/desktop/src/main.ts`, `app/frontend/src/api` and `src/lib/{state-socket,gmux/grid-mux}`. Bind the selected host to each privileged request. Never give arbitrary web content the desktop bridge. Use overlapping workspace names and interrupt one connection while typing into the other. Keep the new bundle opt-in.
>
> **Evidence:**
> Use one PR against `main` in `shllai/grid`. Follow the repository’s test and evidence rules using isolated fixtures. Record verification, limits and downstream handoff in the PR. Keep live workspaces untouched.

## Why

Today `app/desktop` is strictly a remote-origin viewer: `attachHostView` loads `host.url + targetRoute` directly into each `WebContentsView`, assuming the remote server embeds and serves the React SPA (`grid serve`) and that `window.location.origin` IS the Grid daemon.

This breaks down under the headless client–server architecture introduced in SHL-170:

1. **Headless `gridd` serves zero SPA bytes.** Non-API/WS `GET /*` routes return HTTP `404` JSON (`{"code":"headless_server",...}`), so the current viewer cannot render a UI against `gridd` at all.
2. **No offline startup.** Without a locally packaged React bundle inside `Grid.app` / `grid-desktop`, the desktop UI cannot boot or render its shell offline before connecting to a host.
3. **Origin-coupled frontend networking and singletons.** `app/frontend/src/api/{client,grid-client}.ts`, `src/lib/state-socket.ts`, `src/lib/gmux/grid-mux.ts` (including its single global `singletonMux`), `src/lib/relay-mux.ts`, and surface URL builders all hardcode `window.location` and omit `X-Grid-Api-Version` negotiation. Moving the React bundle to a local origin (`grid-app://ui`) without host-scoped connections would break every HTTP/WS call, leak state across hosts with overlapping workspace names or IDs, and allow one host's disconnect to disturb another.
4. **Privilege boundary shift.** When the UI comes from a local app origin instead of `host.url`, Electron's main process can no longer derive host identity from `senderFrame.url` alone; every privileged IPC call must be authoritatively bound to the view's selected host while ensuring arbitrary web content (including web-tile guests) never receives `window.gridShell`.

Keeping the packaged local bundle **opt-in** lets the new client–server desktop path ship, package in CI, and prove full parity (including interactive latency) against two headless `gridd` hosts without disrupting existing `grid serve` viewer users or transition E2E coverage.

## What Changes

### 1. Opt-In Packaged Local React Bundle & Offline Launch

**Files**: `app/desktop/src/bundled-ui.ts` (new, electron-free pure helpers + test), `app/desktop/src/main.ts`, `app/desktop/src/prefs.ts`, `app/desktop/package.json`, `app/desktop/electron-builder.yml`, `scripts/stage-desktop-ui.sh` (new), `scripts/compile-desktop.sh`, `scripts/build-desktop.sh`

- **Staging & packaging**:
  - Build `app/frontend` (`pnpm run build` → `app/frontend/dist/`) and copy its static output into `app/desktop/dist/ui/` via `scripts/stage-desktop-ui.sh` (invoked by `scripts/build-desktop.sh` and desktop packaging/CI steps; `app/desktop/electron-builder.yml` `files:` includes `dist/**`, which automatically bundles `dist/ui/**` while excluding `!dist/**/*.test.js`).
  - `resolveBundledUiDir()` resolves `GRID_DESKTOP_UI_DIR` (if set and existing, for tests/dev harnesses) first, then `join(__dirname, "ui")` (`dist/ui/` inside both unpacked builds and packaged `app.asar`).
- **Opt-in activation (default OFF)**:
  - Bundled UI mode is **opt-in** so existing viewer behavior (`loadURL(host.url + targetRoute)`) remains untouched by default.
  - Precedence (evaluated via pure `resolveBundledUiEnabled(argv, env, prefs)` in `src/bundled-ui.ts`):
    1. Explicit CLI flag `--bundled-ui` (`true`) or `--no-bundled-ui` (`false`)
    2. Explicit env var `GRID_DESKTOP_BUNDLED_UI` (`1`/`true` → `true`, `0`/`false` → `false`)
    3. Persisted desktop pref `prefs.ui.bundledUi` (boolean, default `false`, stored in `<userData>/prefs.json` via `src/prefs.ts`)
  - When opted in, fail clearly (never silently load arbitrary URLs) if `dist/ui/index.html` is absent.
- **Custom privileged protocol (`grid-app://ui/`)**:
  - Register scheme `grid-app` before `app.whenReady()` via:
    ```ts
    protocol.registerSchemesAsPrivileged([
      {
        scheme: "grid-app",
        privileges: {
          standard: true,
          secure: true,
          supportFetchAPI: true,
          corsEnabled: true,
          stream: true,
        },
      },
    ]);
    ```
  - Serve static bundle assets via `protocol.handle("grid-app", ...)` with strict pure resolver (`resolveBundledAssetPath(uiRoot, requestUrl)` in `src/bundled-ui.ts`):
    - Accept only `GET`/`HEAD` and exact host `ui` (`grid-app://ui/...`).
    - Canonicalize and enforce containment inside `uiRoot` (reject `..`, NUL bytes, backslash traversal, symlink escapes).
    - Return HTTP `404` JSON for `/api/*`, `/ws/*`, `/proxy/*`, `/code/*`, `/present/*`, and missing static `/assets/*` files (so any un-scoped relative request fails loudly instead of returning `index.html`).
    - Return `index.html` (`Cache-Control: no-store`) for SPA History-API routes (`/`, `/workspace`, `/workspace/...`, `/plan/...`).
    - Apply strict CSP response headers on `index.html` (no `unsafe-eval`, scripts restricted to `'self'`, `connect-src` allowing `http:`/`https:`/`ws:`/`wss:` for registered hosts, `img-src`/`font-src`/`style-src` for local bundle assets).
- **Offline launch**:
  - When opted into bundled UI with zero registered hosts (or when launched offline with unreachable hosts), the window loads `grid-app://ui/` directly and renders the React app's offline / unconnected host-picker shell cleanly with zero network requests, zero console exceptions, and an inline path to add/connect hosts once reachable.

### 2. Strict Host Binding, Guest Isolation & Bridge Permissions

**Files**: `app/desktop/src/main.ts`, `app/desktop/src/preload.ts`, `app/desktop/src/views.ts`, `app/desktop/src/web-views.ts`, `app/desktop/src/window-open.ts`, `app/desktop/src/bundled-ui.ts`

- **Authoritative host binding per view**:
  - Preserve `app/desktop`'s per-(window, host) `WebContentsView` + multi-window architecture (`src/views.ts`), where each host view is bound in main to an immutable `hostId` (plus offline sentinel `__offline__` when no host is selected yet).
  - Expose read-only host binding on `window.gridShell.host` (`get(): Promise<ShellHostBinding>`, `onChanged(cb): () => void` via `host:binding` / `host:binding-changed`), returning `{ mode: "bundled" | "viewer", hostId: string | null, name: string | null, origin: string | null, canonicalUrl?: string }`, resolved strictly from `findViewByWebContentsId(views, event.sender.id)` in main.
- **Bind the selected host to every privileged request**:
  - Every host-scoped privileged IPC handler (`badge:set`, `accent:set`, `nameplate:set`, `canonical-url:set`, `host-identity:set`, `tailscale:expect-rename`, `web:*`, `shell:popout`, plus `servers:*` / `hosts:*`) resolves the sender's authoritative `ViewEntry` in `views` from `event.sender.id` and verifies:
    1. **Frame origin & main-frame gate**: In bundled mode, `event.senderFrame` MUST be the main frame (`event.senderFrame === event.sender.mainFrame`) AND its URL MUST have exact origin `grid-app://ui`. Any subframe/iframe or non-bundled arbitrary URL is rejected immediately.
    2. **Host-binding match**: Host-scoped requests from bundled UI include `hostId` (via `gridShell` wrappers); main verifies `payload.hostId === entry.hostId` (rejecting mismatched or missing `hostId` with a structured `"host binding mismatch"` error so stale or cross-host requests can never act on another host's guests, badge, accent, popouts, or host metadata). Offline views (`__offline__`) are permitted only host-list / probe / add / switch / prefs operations — never host-scoped mutations (`badge:set`, `web:*`, `shell:popout`, etc.).
- **Guest isolation & zero-bridge invariant**:
  - Web-tile guest `WebContentsView`s (`persist:rk-web:<host.id>`) MUST continue using `guestWebPreferences(host)` with **no `preload`**, `sandbox: true`, `contextIsolation: true`, `nodeIntegration: false`, deny-all `setPermissionRequestHandler`, and scheme-only navigation guard (`http:`/`https:` only; `grid-app:` and `file:` explicitly denied in `guestNavigationAction`).
  - Arbitrary `http(s)` web content (in web-tile guests, iframes, or redirected navigations) NEVER receives `window.gridShell`, NEVER accesses bundled-UI storage/cookies, NEVER shares cookies across different hosts' `persist:rk-web:<host.id>` partitions, and is rejected by every IPC handler.
- **Bundled-UI outbound confinement & WebSocket Origin hygiene**:
  - Register `webRequest.onBeforeSendHeaders` and `webRequest.onBeforeRequest` scoped strictly to bundled-UI host `webContentsId`s (never affecting web-tile guests or legacy viewer views):
    - **Outbound confinement**: A bundled-UI view bound to Host A (`hostA.url`) may only reach `grid-app://ui/*` and Host A's bound origin (`hostA.url` or its validated `canonicalUrl`); requests to any OTHER registered host's `/api/*` or `/ws/*` from Host A's view are blocked fail-closed.
    - **WebSocket header hygiene without weakening `gridd`**: On WebSocket upgrade requests (`ws:`/`wss:`) from a bound bundled-UI view targeting THAT view's bound host on `/ws/state`, `/ws/grid/terminals`, `/ws/terminals`, or `/ws/gui/*` (never `/ws/tunnel`), strip `Origin` and `Sec-Fetch-Site` so `gridd`'s `checkSharedWSOrigin` (`app/backend/api/ws_origin.go`) admits the native desktop client under its existing non-browser rule — keeping zero extra proxy hops on terminal I/O and keeping `gridd`'s browser CSWSH protection completely intact.

### 3. Certificate & API Version Failure Handling (Fail-Closed)

**Files**: `app/desktop/src/api-version.ts` (new, pure), `app/desktop/src/main.ts`, `app/desktop/src/recover.ts`, `app/frontend/src/lib/host-connection.ts`, `app/frontend/src/api/client.ts`, `app/frontend/src/api/grid-client.ts`

- **TLS certificate failures (fail-closed)**:
  - Keep **no** `certificate-error` bypass handler anywhere in `app/desktop/src/main.ts`. Invalid, self-signed, expired, or hostname-mismatched certificates MUST fail closed across `net.fetch` health probes, renderer `fetch`, and `WebSocket` handshakes.
  - Detect and classify certificate errors (`ERR_CERT_*`, `CERT_*`, `DEPTH_ZERO_SELF_SIGNED_CERT`, `SELF_SIGNED_CERT_IN_CHAIN`, `UNABLE_TO_VERIFY_LEAF_SIGNATURE`, `ERR_TLS_CERT_ALTNAME_INVALID`) into a structured `"cert_error"` state with actionable user-facing error details and zero bypass controls.
- **API version negotiation & HTTP `426` handling**:
  - Define shared client API constants (`GRID_CLIENT_API_CURRENT = 1`, `GRID_CLIENT_API_MIN = 1`, `GRID_CLIENT_API_MAX = 1`, `GRID_API_VERSION_HEADER = "X-Grid-Api-Version"`) matching `app/backend/api/version_guard.go`.
  - Pure `checkServerApiCompatibility(healthApi, clientMin, clientMax)` evaluates `GET /api/health`'s `api: { current, min, max, header }`:
    - If `api` is present and `[clientMin, clientMax]` does not overlap `[api.min, api.max]`, return `{ ok: false, negotiated: null, reason: ... }` and transition connection state to `"version_incompatible"` without opening `/ws/state`, `/ws/grid/terminals`, or sending any mutating `POST`.
    - If `api` is absent (pre-negotiation transition server), allow iff `clientMin <= 1 <= clientMax`, selecting version `1`.
    - Otherwise negotiate `Math.min(clientMax, api.max)` (or `api.current` when within `[clientMin, clientMax]`).
  - Send `X-Grid-Api-Version: <negotiated>` on every mutating `POST /api/*` call from `client.ts` and `grid-client.ts`.
  - When a server responds HTTP `426 Upgrade Required` (`code: "incompatible_api_version"` or `"incompatible_schema_version"`), surface a typed `ApiError` / `GridApiError`, transition the host connection into `"version_incompatible"` (stopping reconnect storms), and render clear upgrade/rollback guidance in the UI.

### 4. Host-Scoped Frontend Connections (HTTP, StateSocket, GridTerminalMux & Aux Surfaces)

**Files**: `app/frontend/src/lib/host-connection.ts` (new), `app/frontend/src/api/client.ts`, `app/frontend/src/api/grid-client.ts`, `app/frontend/src/lib/state-socket.ts`, `app/frontend/src/lib/gmux/grid-mux.ts`, `app/frontend/src/lib/relay-mux.ts`, `app/frontend/src/lib/shell.ts`, `app/frontend/src/contexts/session-context.tsx`, `app/frontend/src/contexts/grid-workspace-context.tsx`, `app/frontend/src/components/grid-terminal/grid-terminal.tsx`, `app/frontend/src/components/gui-surface.tsx`, `app/frontend/src/lib/web-url.ts`, `app/frontend/src/lib/mcp-endpoint.ts`, `app/frontend/src/app.tsx`

- **`HostConnection` (`app/frontend/src/lib/host-connection.ts`)**:
  - Centralizes the active view's host target (`hostId`, `origin`, `wsOrigin`, `mode: "bundled" | "viewer"`, `negotiatedApiVersion`, `health`, `status`, `error`) and exposes:
    - `getActiveHostConnection()` / `setActiveHostConnection(conn)` / `subscribeHostConnection(cb)`
    - `resolveHostHttpUrl(path, conn?)`: prefixes root-relative `/api/*`, `/code/*`, `/proxy/*`, `/present/*`, `/files/*` with `conn.origin` (returning `path` unchanged in viewer mode when `conn.origin === window.location.origin` for 100% browser parity).
    - `resolveHostWsUrl(path, conn?)`: builds `ws(s)://<host>/ws/...` from `conn.origin`.
    - `hostStorageKey(baseKey, conn?)`: namespaces per-host browser storage keys (`grid:host:<hostId>:<baseKey>`) in bundled mode so two hosts with identical workspace slugs/names/tab IDs never share localStorage caches (unread state, focus memory, drafts, sidebar expansion).
    - `bootstrapBundledHostConnection()`: on app boot when `window.location.protocol === "grid-app:"`, reads `window.gridShell.host.get()`, probes `GET <origin>/api/health` for TLS + version negotiation + durable `host.id`, and enters `"offline"`, `"connected"`, `"cert_error"`, or `"version_incompatible"` accordingly before mounting host-bound streams.
- **HTTP clients (`app/frontend/src/api/client.ts`, `app/frontend/src/api/grid-client.ts`)**:
  - Route all `fetch` calls through a host-aware helper (`hostFetch(path, init, conn?)`) that resolves URLs via `resolveHostHttpUrl`, injects `X-Grid-Api-Version` on `POST` requests, keys `deduplicatedFetch`'s `inFlight` map on the resolved absolute URL (preventing cross-host GET coalescing), and reports HTTP `426` to `HostConnection` fail-closed.
  - Guard all `window.gridShell` privileged calls in `app/frontend/src/lib/shell.ts` to attach the active `hostId` when running in bundled mode.
- **State stream (`app/frontend/src/lib/state-socket.ts`)**:
  - Extend `StateSocket` constructor to accept optional `opts?: { baseUrl?: string; hostId?: string; connID?: string }`, resolving `/ws/state` via `opts.baseUrl` or `resolveHostWsUrl("/ws/state")` instead of hardcoding `window.location`.
  - Ensure connection status, reconnect backoff, subscriptions, and snapshots belong strictly to that `StateSocket` instance.
- **Grid terminal mux (`app/frontend/src/lib/gmux/grid-mux.ts`)**:
  - Extend `GridTerminalMux` constructor to accept `{ hostKey?: string; wsUrl?: string }` and expose `onConnectionChange` / `connectionState` callbacks.
  - Replace the single un-scoped `singletonMux` with a host-scoped registry:
    ```ts
    const muxPool = new Map<string, GridTerminalMux>();
    export function getGridTerminalMux(hostKey?: string, wsUrl?: string): GridTerminalMux;
    export function disposeGridTerminalMux(hostKey: string): void;
    ```
  - Key each pool entry on normalized `hostKey` (`hostId || origin`). Two hosts with overlapping `mux_id`, `terminalId` (`1`), workspace slug, or tab IDs get distinct `GridTerminalMux` sockets, distinct `streamId` allocators, distinct `lastSeenSeq` resync cursors, distinct owner/observer (`takeOwnership` / `isOwner`) state, and independent reconnect timers.
  - Interrupting Host A's `/ws/grid/terminals` socket (server stop, TCP reset, or network drop) affects ONLY Host A's `GridTerminalMux` — Host B's terminal continues accepting keystrokes, rendering output, and resizing with zero interruption; when Host A returns, Host A's `GridTerminalMux` reconnects and resyncs cleanly.
- **Other host-origin consumers**:
  - Parameterize `RelayMux` (`app/frontend/src/lib/relay-mux.ts`) and update `gui-surface.tsx` (`/ws/gui/host`), `code-surface.tsx` (`/code`), `web-url.ts` / `plan-artifacts.ts` / `mcp-endpoint.ts` / `titlebar-strip.tsx` / `settings-remote-panel.tsx` / `shell-notifications.ts` to derive host origin from `HostConnection` rather than `window.location.origin`.

### 5. Desktop CI Packaging, Two-Host E2E Verification & Latency Comparison

**Files**: `.github/workflows/ci.yml`, `.github/workflows/release.yml`, `app/desktop/tests/e2e/bundled-ui-two-hosts.spec.ts` (new), `app/desktop/tests/demo/bundled-ui-two-hosts.demo.ts` (new), `scripts/bench-desktop-latency.mjs` (or Playwright benchmark spec under `app/desktop/tests/e2e/`), `scripts/test-desktop-e2e.sh`

- **Desktop CI & Release packaging**:
  - `.github/workflows/ci.yml` (`desktop` job): build and stage `app/frontend/dist/` into `app/desktop/dist/ui/`, run `electron-builder --linux --dir --publish never` (or unpack check on shard 1) verifying the packaged app ships `dist/ui/index.html` and assets, and run desktop unit + Electron E2E shards (keeping each shard strictly under Constitution § Fast Feedback's 6-minute wall-clock budget).
  - `.github/workflows/release.yml` (`desktop-macos`, `desktop-linux`, `desktop-windows`): install `app/frontend` deps, build & stage the React bundle into `app/desktop/dist/ui/` before `electron-builder`, so every released desktop installer bundles the opt-in local React UI.
- **Automated unit & Electron E2E acceptance suite (all isolated fixtures, zero live workspaces touched)**:
  1. **Offline boot**: launch packaged/staged Electron with `--bundled-ui` and empty `hosts.json` (no server running) → React bundle loads from `grid-app://ui/` offline and renders cleanly.
  2. **Two isolated headless `gridd` hosts with overlapping workspace names/IDs**: spin up Host A (`gridd` on isolated port + temp `XDG_STATE_HOME` A + isolated `gmuxd` A) and Host B (`gridd` on isolated port + temp `XDG_STATE_HOME` B + isolated `gmuxd` B), both creating a workspace named/slugged `shared-ws` with tab `dev` and terminal streams.
  3. **Guest isolation & bridge permissions**: open web-tile guests on Host A and Host B pointing to isolated stub HTTP origins; prove `window.gridShell === undefined` inside guests, separate `persist:rk-web:<hostId>` cookies/storage between Host A, Host B, and bundled UI, and main-process rejection of cross-host / mismatched-`hostId` / subframe privileged IPC calls.
  4. **Certificate failure (fail-closed)**: connect to an isolated local HTTPS server presenting a self-signed certificate → verify fail-closed refusal (no bypass) and certificate-error UI state.
  5. **Version failure (fail-closed)**: connect to an isolated stub advertising incompatible `api: { current: 99, min: 99, max: 99 }` and verify fail-closed negotiation refusal; also verify HTTP `426 Upgrade Required` on a write transitions fail-closed without mutating state.
  6. **Resize, ownership, resync, and disconnect under concurrent typing**: open Host A and Host B simultaneously (two Electron windows), verify PTY resize (`stty size`) on each host independently, verify owner/observer takeover (`isOwner` / `takeOwnership`) across two views of the same host, **kill/interrupt Host A `gridd` while continuously typing into Host B's terminal** → assert every keystroke typed into Host B lands intact with zero disruption, then restart Host A `gridd` on the same isolated `XDG_STATE_HOME` and assert Host A reconnects, preserves its `gmuxd` terminal identity, and resyncs output cleanly.
- **Interactive latency comparison**:
  - Run a repeatable isolated keystroke→echo latency measurement (`p50`/`p95`/`p99` ms over N keystrokes) comparing the opt-in bundled Electron UI against the existing remote-origin Electron viewer (`grid serve`) on the same isolated rig, and record the resulting table and any deltas/caveats in the PR body.
- **PR Evidence (`just demo`)**:
  - Add `app/desktop/tests/demo/bundled-ui-two-hosts.demo.ts` producing a private-Xvfb shell recording via `just demo bundled-ui-two-hosts` demonstrating offline launch, two-host connection with overlapping workspace names, typing into Host B while Host A is interrupted, and Host A resync.

## Affected Memory

- `hexokit/desktop-shell`: (modify) Document opt-in packaged local React bundle (`grid-app://ui/`), offline boot, host-bound privileged IPC gating, outbound confinement & WebSocket header scoping, TLS/API-version fail-closed handling, and desktop CI/release UI staging.
- `hexokit/ui/routes-and-shell`: (modify) Document `HostConnection` abstraction, offline bundled-UI shell state, and host-scoped URL/storage resolution.
- `hexokit/ui/grid-terminal`: (modify) Document host-scoped `GridTerminalMux` pool (`getGridTerminalMux(hostKey, wsUrl)`) and per-host stream/ownership/resync isolation.
- `hexokit/api-and-sockets`: (modify) Document frontend `X-Grid-Api-Version` negotiation, `426` fail-closed handling, and host-scoped `StateSocket` / `GridTerminalMux` / `RelayMux` connections.
- `hexokit/build-and-release`: (modify) Document frontend bundle staging into `app/desktop/dist/ui/` in `build-desktop.sh`, desktop CI packaging verification, and `release.yml`.

## Impact

- **Desktop shell**: `app/desktop/src/{main,preload,prefs,views,web-views,window-open,recover}.ts`, new `app/desktop/src/{bundled-ui,api-version}.ts` + unit tests, `app/desktop/electron-builder.yml`, `app/desktop/package.json`
- **Frontend**: new `app/frontend/src/lib/host-connection.ts`, `app/frontend/src/api/{client,grid-client}.ts`, `app/frontend/src/lib/{state-socket,relay-mux,shell,web-url,mcp-endpoint,plan-artifacts,shell-notifications}.ts`, `app/frontend/src/lib/gmux/grid-mux.ts`, `app/frontend/src/contexts/{session-context,grid-workspace-context}.tsx`, `app/frontend/src/components/{grid-terminal/grid-terminal,gui-surface,desktop-shell/titlebar-strip,settings-remote-panel}.tsx`, `app/frontend/src/app.tsx`
- **Backend**: No relaxation of `app/backend/api/ws_origin.go` or `app/backend/api/version_guard.go` required (existing `gridd` CORS `AllowedHeaders` already includes `X-Grid-Api-Version` and `checkSharedWSOrigin` already admits Origin-less non-browser clients).
- **CI / Packaging / Tests**: `.github/workflows/{ci,release}.yml`, `scripts/{stage-desktop-ui,compile-desktop,build-desktop,test-desktop-e2e}.sh`, `app/desktop/tests/e2e/bundled-ui-two-hosts.spec.ts`, `app/desktop/tests/demo/bundled-ui-two-hosts.demo.ts`, latency comparison harness.

## Open Questions

None — all requirements, security boundaries, upstream `gridd` contracts (SHL-170), and opt-in rollout constraints are defined in the SHL-173 issue brief and codebase.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Gate the local React bundle behind an opt-in switch (`--bundled-ui` / `GRID_DESKTOP_BUNDLED_UI=1` / `prefs.ui.bundledUi`, default `false`) | Issue brief explicitly mandates "Keep the new bundle opt-in"; layered CLI > env > pref precedence matches existing desktop conventions and enables deterministic A/B latency comparison | S:85 R:90 A:85 D:80 |
| 2 | Confident | Serve the staged local React bundle on a custom privileged Electron scheme `grid-app://ui/` (`protocol.registerSchemesAsPrivileged` + `protocol.handle`) instead of `file://` or a local HTTP server | Preserves TanStack Router History API routes and Vite `/assets/*` paths with zero open ports offline and gives an immutable origin distinct from arbitrary `http(s)` web content for IPC gating | S:75 R:75 A:85 D:75 |
| 3 | Confident | Route bundled-UI HTTP/WS directly to each bound host origin and strip `Origin`/`Sec-Fetch-Site` in main `webRequest.onBeforeSendHeaders` only for bound bundled-UI views targeting their own host's `/ws/{state,grid/terminals,terminals,gui}` paths | Preserves native TLS certificate fail-closed behavior and interactive terminal latency parity (zero extra proxy hop) while keeping `gridd`'s `checkSharedWSOrigin` browser CSWSH defense untouched | S:70 R:70 A:80 D:65 |
| 4 | Confident | Retain per-(window, host) `WebContentsView` + multi-window topology with authoritative main-process `hostId` binding per view and host-scoped `HostConnection`/`StateSocket`/`GridTerminalMux` pools in frontend | Supports both warm single-window host switching and simultaneous two-window two-host operation (typing into Host B while interrupting Host A) while keeping existing `views.ts`/`web-views.ts` semantics intact | S:80 R:70 A:85 D:75 |
| 5 | Certain | Negotiate `[1, 1]` against `GET /api/health` `api.{min,max}` (with pre-negotiation legacy fallback for `1`), send `X-Grid-Api-Version: 1` on mutating `POST /api/*` requests, and fail closed on version mismatch or HTTP `426` | Directly determined by SHL-170 (`app/backend/api/version_guard.go`, `router.go` CORS `AllowedHeaders`) and Constitution § Client–Server Transition & Opt-In Migration | S:90 R:85 A:95 D:90 |
| 6 | Certain | Stage `app/frontend/dist/` into `app/desktop/dist/ui/` in `scripts/build-desktop.sh`, verify unpacked desktop packaging in `.github/workflows/ci.yml`, and stage in `.github/workflows/release.yml` across macOS/Linux/Windows desktop jobs | Directly requested ("Package it in desktop CI") and fits existing `electron-builder.yml` `files: ["dist/**"]` and workflow structure | S:85 R:85 A:90 D:85 |
| 7 | Confident | Compare interactive terminal keystroke→echo latency (`p50`/`p95`/`p99`) between opt-in bundled UI and existing viewer mode on the same isolated rig via Electron Playwright | Directly answers "Compare interactive latency with the existing viewer" without touching live workspaces or requiring manual timing | S:75 R:85 A:80 D:75 |

7 assumptions (3 certain, 4 confident, 0 tentative, 0 unresolved).
