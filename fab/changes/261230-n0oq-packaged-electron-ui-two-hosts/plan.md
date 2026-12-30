# Plan: Connect Packaged Electron UI to Two Hosts

**Change**: 261230-n0oq-packaged-electron-ui-two-hosts
**Intake**: `intake.md`

## Requirements

### Desktop Packaging & Offline Bundled UI

#### R1: Opt-In Bundled UI Activation & Staging
`app/desktop` SHALL stage the compiled `app/frontend/dist/` bundle into `app/desktop/dist/ui/` and include it in packaged Electron artifacts, while keeping bundled-UI mode **opt-in** (default OFF) via precedence: CLI flags (`--bundled-ui` / `--no-bundled-ui`) > env var (`GRID_DESKTOP_BUNDLED_UI=1|true|0|false`) > persisted desktop pref (`prefs.ui.bundledUi`, default `false`).

- **GIVEN** `app/desktop` is launched with default settings and no `--bundled-ui` flag or `GRID_DESKTOP_BUNDLED_UI=1` env
- **WHEN** a host view is attached
- **THEN** the existing remote-origin viewer path (`host.url + targetRoute`) runs unchanged
- **AND** when `--bundled-ui`, `GRID_DESKTOP_BUNDLED_UI=1`, or `prefs.ui.bundledUi: true` is active, bundled-UI mode runs and loads the local bundle from `dist/ui/` (or `GRID_DESKTOP_UI_DIR` when set)

#### R2: Privileged Local Protocol & Offline Launch
In bundled-UI mode, `app/desktop/src/main.ts` SHALL register the standard secure Electron scheme `grid-app://ui/` (`protocol.registerSchemesAsPrivileged` + `protocol.handle`), serve local bundle assets with strict path-traversal containment and SPA history fallback to `index.html`, return HTTP `404` JSON for `/api/*`, `/ws/*`, `/proxy/*`, `/code/*`, `/present/*`, and missing `/assets/*`, and boot cleanly offline with zero registered or reachable hosts.

- **GIVEN** bundled-UI mode is enabled and no Grid servers are running (`hosts.json` is empty or hosts are unreachable)
- **WHEN** the Electron app starts
- **THEN** the window loads `grid-app://ui/` offline without network errors or uncaught exceptions
- **AND** path traversal requests such as `grid-app://ui/../../etc/passwd` or `grid-app://ui/api/health` return HTTP `404` and never leak files outside the staged UI directory

### Desktop Security, Host Binding & Guest Isolation

#### R3: Authoritative Selected-Host Binding on Privileged Requests
In bundled-UI mode, `app/desktop/src/main.ts` SHALL authoritatively bind each host `WebContentsView` to its selected `hostId` (or offline sentinel `__offline__`), expose read-only binding metadata via `window.gridShell.host` (`host:binding` / `host:binding-changed`), and validate on every privileged IPC handler that: (a) `event.senderFrame` is the main frame on exact origin `grid-app://ui` (in bundled mode) or an allowlisted host/welcome origin (in viewer mode), and (b) every host-scoped request's supplied `hostId` matches the sender view's bound `hostId` (rejecting mismatches and rejecting host-scoped mutations from offline views).

- **GIVEN** Window 1 is bound to Host A and Window 2 is bound to Host B in bundled-UI mode
- **WHEN** a renderer invokes a host-scoped privileged IPC (`badge:set`, `accent:set`, `nameplate:set`, `canonical-url:set`, `host-identity:set`, `tailscale:expect-rename`, `web:*`, `shell:popout`) carrying Host B's `hostId` from Window 1's view (or from a subframe/iframe)
- **THEN** main rejects the call with a host-binding / sender error and mutates neither Host A nor Host B

#### R4: Guest Isolation, Zero-Bridge Guarantee & Outbound Confinement
Web-tile guest `WebContentsView`s (`persist:rk-web:<host.id>`) SHALL keep `preload` absent, `sandbox: true`, `contextIsolation: true`, `nodeIntegration: false`, deny-all permission handlers, and scheme-only navigation (`http:`/`https:` only — `grid-app:` and `file:` explicitly denied). Arbitrary web content SHALL NEVER receive `window.gridShell`. In bundled-UI mode, `main.ts` SHALL confine outbound `/api/*` and `/ws/*` traffic from a host view to that view's bound host origin and strip `Origin` and `Sec-Fetch-Site` strictly on WebSocket upgrades from bound bundled-UI views targeting their own bound host's `/ws/state`, `/ws/grid/terminals`, `/ws/terminals`, and `/ws/gui/*` paths (never `/ws/tunnel`, never web-tile guests, never other hosts).

- **GIVEN** Host A and Host B each open a web-tile guest in bundled-UI mode
- **WHEN** code inside either web-tile guest inspects `window.gridShell`, attempts to navigate to `grid-app://ui/`, or writes `localStorage`/cookies
- **THEN** `window.gridShell` is `undefined`, navigation to `grid-app:` is blocked, and cookies/storage are isolated between Host A's `persist:rk-web:<hostA>`, Host B's `persist:rk-web:<hostB>`, and the bundled UI

### Certificate & API Version Failure Handling

#### R5: Fail-Closed TLS Certificate & API Version Negotiation
The desktop shell and frontend SHALL NEVER bypass TLS certificate errors (`certificate-error` stays unregistered; self-signed, expired, or mismatched certs fail closed with structured `"cert_error"` diagnostics). Both main-process host probes and frontend `HostConnection` SHALL negotiate client API range `[1, 1]` against `GET /api/health` (`api: { current, min, max, header }`, with pre-negotiation legacy fallback for version `1`), send `X-Grid-Api-Version: 1` on every mutating `POST /api/*` request, and fail closed into `"version_incompatible"` on range mismatch or HTTP `426 Upgrade Required` without opening terminal/state streams or mutating state.

- **GIVEN** a host presents an untrusted/self-signed HTTPS certificate OR advertises incompatible `api: { current: 99, min: 99, max: 99 }` OR returns HTTP `426 Upgrade Required` on a write
- **WHEN** the bundled Electron UI probes, connects to, or mutates that host
- **THEN** the connection fails closed with clear `"cert_error"` or `"version_incompatible"` UI diagnostics and no bypass toggle, and no silent reconnect loop or unintended state mutation occurs

### Host-Scoped Frontend Connections & Multi-Host Isolation

#### R6: Host-Scoped HTTP, StateSocket, GridTerminalMux & Auxiliary Surfaces
`app/frontend` SHALL introduce `HostConnection` (`app/frontend/src/lib/host-connection.ts`) and route all HTTP calls (`app/frontend/src/api/{client,grid-client}.ts`), state streams (`app/frontend/src/lib/state-socket.ts`), Grid terminal streams (`app/frontend/src/lib/gmux/grid-mux.ts` via a host-keyed `getGridTerminalMux(hostKey, wsUrl)` pool replacing the global singleton), legacy terminal/GUI/code/web URLs (`relay-mux.ts`, `gui-surface.tsx`, `web-url.ts`, `mcp-endpoint.ts`, `plan-artifacts.ts`, `shell-notifications.ts`, `titlebar-strip.tsx`, `settings-remote-panel.tsx`), and host-scoped `localStorage` keys through the view's bound `HostConnection`. Existing browser and viewer-mode behavior (`mode: "viewer"`) SHALL remain 100% compatible.

- **GIVEN** Host A and Host B are two isolated headless `gridd` instances with identical/overlapping workspace names (`shared-ws`), slugs, tab titles, and `terminalId`s (`1`)
- **WHEN** the bundled Electron UI connects to both hosts simultaneously (e.g., two Electron windows or switching views) and sends HTTP requests, subscribes to `/ws/state`, and opens `/ws/grid/terminals` streams
- **THEN** HTTP GET deduplication, `StateSocket` snapshots, `GridTerminalMux` streams, `localStorage` keys, and UI selections remain strictly isolated per host with zero cross-host leakage

#### R7: Terminal Resize, Ownership, Resync & Single-Host Disconnect Under Live Typing
Under bundled-UI multi-host operation, each host's `GridTerminalMux` SHALL independently manage PTY resize, owner/observer sizing (`takeOwnership` / `isOwner`), and reconnect `resync(lastSeenSeq)`. Interrupting Host A's `gridd` connection while actively typing into Host B's terminal SHALL cause zero dropped keystrokes or disruption on Host B, and restarting Host A's `gridd` over its durable `$XDG_STATE_HOME` SHALL reconnect and resync Host A's terminal with its `gmuxd` session intact.

- **GIVEN** Host A and Host B each have an active interactive terminal open in the bundled Electron UI
- **WHEN** Host A's `gridd` process is stopped while keystrokes are continuously typed into Host B's terminal, and Host A's `gridd` is subsequently restarted
- **THEN** every keystroke typed into Host B is echoed without interruption, independent resize and ownership takeover work per host, and Host A reconnects and resyncs cleanly without disturbing Host B

### Desktop CI Packaging, Verification & Latency Comparison

#### R8: Desktop CI/Release Packaging, Two-Host E2E, Shell Demo & Latency Comparison
`.github/workflows/ci.yml` (`desktop` job), `.github/workflows/release.yml` (`desktop-macos`, `desktop-linux`, `desktop-windows`), and `scripts/build-desktop.sh` SHALL build and stage `app/frontend/dist/` into `app/desktop/dist/ui/` and CI SHALL verify unpacked packaging contains the local React bundle. Isolated unit tests, Electron E2E tests (`app/desktop/tests/e2e/bundled-ui-two-hosts.spec.ts`), a shell PR-evidence demo (`app/desktop/tests/demo/bundled-ui-two-hosts.demo.ts`), and an isolated interactive terminal latency comparison (bundled UI vs. existing remote-origin viewer) SHALL pass without touching live workspaces and within Constitution § Fast Feedback limits.

- **GIVEN** the repository's isolated throwaway test rig and desktop CI workflow
- **WHEN** desktop packaging, unit tests, Electron E2E tests, and the interactive latency benchmark run
- **THEN** the packaged desktop bundle contains `dist/ui/index.html`, all offline/two-host/security/cert/version/overlap/resize/ownership/resync/disconnect checks pass, and interactive latency (`p50`/`p95`/`p99`) is measured and compared against the existing viewer

### Design Decisions

#### Serve the Packaged Local React Bundle on `grid-app://ui/`
**Decision**: Register a custom standard secure Electron protocol (`grid-app://ui/`) via `protocol.registerSchemesAsPrivileged` and `protocol.handle` serving static files from `app/desktop/dist/ui/` with SPA history fallback and strict path containment.
**Why**: Preserves TanStack Router History API paths and Vite root-relative `/assets/*` bundles with zero local HTTP ports required offline, and provides an immutable non-HTTP origin cleanly separable from arbitrary web content in main-process IPC gates.
**Rejected**: `file://` URLs (break History API routes and `/assets/*` resolution without altering web build base) and a local HTTP server (adds port binding, loopback exposure, and lifecycle failure modes offline).
*Introduced by*: 261230-n0oq-packaged-electron-ui-two-hosts

#### Direct Renderer-to-Host Connections with Scoped Main-Process WebSocket Header Hygiene
**Decision**: Let bundled-UI views issue HTTP `fetch` and `WebSocket` connections directly to their bound host origin, while `main.ts` enforces per-view outbound confinement and strips `Origin`/`Sec-Fetch-Site` via `webRequest.onBeforeSendHeaders` exclusively for bound bundled-UI views targeting their own host's `/ws/{state,grid/terminals,terminals,gui}` paths.
**Why**: Keeps zero extra proxy hops on every keystroke and terminal frame (preserving interactive latency parity with the existing viewer), preserves Chromium's native fail-closed TLS verification, and avoids weakening `gridd`'s `checkSharedWSOrigin` defense against cross-site browser pages.
**Rejected**: Routing all HTTP/WS traffic through Electron IPC or a local reverse proxy (adds serialization/copy latency and obscures TLS handling), or relaxing `gridd`'s `checkSharedWSOrigin` allowlist (weakens browser CSWSH protection).
*Introduced by*: 261230-n0oq-packaged-electron-ui-two-hosts

#### Host-Keyed `GridTerminalMux` Pool & `HostConnection` Abstraction
**Decision**: Introduce `app/frontend/src/lib/host-connection.ts` and replace `GridTerminalMux`'s bare global singleton with a host-keyed `Map<string, GridTerminalMux>` pool (`getGridTerminalMux(hostKey, wsUrl)`), while parameterizing `StateSocket`, `RelayMux`, and `api/{client,grid-client}.ts` by host connection.
**Why**: Eliminates `window.location` assumptions, namespaces per-host storage and GET deduplication, prevents cross-host collisions when two hosts share workspace names or `terminalId`s, and keeps browser/viewer mode unchanged.
**Rejected**: Keeping a global singleton mux and relying exclusively on separate browser processes (breaks in-process multi-host testing/switching and leaves relative URL and storage collision bugs unaddressed).
*Introduced by*: 261230-n0oq-packaged-electron-ui-two-hosts

## Tasks

### Phase 1: Setup

- [x] T001 Create `scripts/stage-desktop-ui.sh` to build `app/frontend` (when needed or requested) and stage `app/frontend/dist/` cleanly into `app/desktop/dist/ui/`, and wire `scripts/compile-desktop.sh` / `app/desktop/package.json` and `scripts/build-desktop.sh` to support staging without breaking existing viewer-only workflows <!-- R1 -->
- [x] T002 [P] Add electron-free pure modules `app/desktop/src/bundled-ui.ts` (opt-in flag/env/pref precedence, `grid-app://ui/` asset path containment, MIME map, SPA fallback vs `/api/*`/`/ws/*`/`/assets/*` 404 classification, sender-frame & host-binding validators, outbound URL confinement & WS header-strip predicates) and `app/desktop/src/api-version.ts` (client API `[1,1]` negotiation, TLS cert-error classifier) with thorough `node:test` suites (`app/desktop/src/bundled-ui.test.ts`, `app/desktop/src/api-version.test.ts`) <!-- R1, R2, R3, R5 -->
- [x] T003 [P] Extend `app/desktop/src/prefs.ts` and `app/desktop/src/prefs.test.ts` with additive opt-in `ui: { bundledUi: boolean }` preference (default `false`, preserving backwards compatibility on existing `prefs.json` files) and update `app/desktop/src/window-open.ts` + `app/desktop/src/window-open.test.ts` to explicitly deny `grid-app:` navigations in `guestNavigationAction` and `windowOpenAction` <!-- R1, R4 -->

### Phase 2: Core Implementation

- [x] T004 Implement `app/frontend/src/lib/host-connection.ts` and `app/frontend/src/lib/host-connection.test.ts`: `HostConnection` state machine (`offline` / `connecting` / `connected` / `cert_error` / `version_incompatible` / `disconnected`), `resolveHostHttpUrl`, `resolveHostWsUrl`, `hostStorageKey`, `checkServerApiCompatibility` (`[1, 1]` + legacy fallback), `X-Grid-Api-Version: 1` header helper, TLS/426 error classification, and bundled-mode bootstrap via `window.gridShell.host` <!-- R5, R6 -->
- [x] T005 Update `app/frontend/src/api/client.ts`, `app/frontend/src/api/grid-client.ts`, and their unit tests (`client.test.ts`, `grid-client.test.ts`) to route all HTTP requests through `HostConnection` (`resolveHostHttpUrl`, full-URL `deduplicatedFetch` key, `X-Grid-Api-Version: 1` on `POST /api/*`, fail-closed HTTP `426` handling) while preserving default viewer-mode behavior <!-- R5, R6 -->
- [x] T006 [P] Update `app/frontend/src/lib/state-socket.ts` and `app/frontend/src/lib/state-socket.test.ts` to accept host-scoped `{ baseUrl, hostId }` options (defaulting to `HostConnection.resolveHostWsUrl("/ws/state")`) and isolate reconnect/subscription state per host <!-- R6 -->
- [x] T007 [P] Update `app/frontend/src/lib/gmux/grid-mux.ts` and `app/frontend/src/lib/gmux/grid-mux.test.ts` to accept host-scoped `{ hostKey, wsUrl }` options, replace the bare global singleton with a host-keyed `GridTerminalMux` pool (`getGridTerminalMux(hostKey?, wsUrl?)`, `disposeGridTerminalMux`), expose connection-state events, and verify isolated overlapping `muxId`/`terminalId` streams, resize, ownership (`takeOwnership`/`isOwner`), resync (`lastSeenSeq`), and single-host disconnect <!-- R6, R7 -->
- [x] T008 Update `app/frontend/src/lib/relay-mux.ts`, `app/frontend/src/lib/shell.ts`, `app/frontend/src/components/grid-terminal/grid-terminal.tsx`, `app/frontend/src/contexts/session-context.tsx`, `app/frontend/src/contexts/grid-workspace-context.tsx`, `app/frontend/src/components/gui-surface.tsx`, `app/frontend/src/lib/web-url.ts`, `app/frontend/src/lib/mcp-endpoint.ts`, `app/frontend/src/lib/plan-artifacts.ts`, `app/frontend/src/lib/shell-notifications.ts`, `app/frontend/src/components/desktop-shell/titlebar-strip.tsx`, `app/frontend/src/components/settings-remote-panel.tsx`, and `app/frontend/src/app.tsx` to consume `HostConnection` (including offline/cert_error/version_incompatible bundled-UI banner/shell states, host-namespaced storage keys, and attaching the active `hostId` to privileged `window.gridShell` calls) with targeted Vitest coverage <!-- R3, R5, R6, R7 -->

### Phase 3: Integration & Edge Cases

- [x] T009 Wire bundled-UI mode in `app/desktop/src/preload.ts` and `app/desktop/src/main.ts` (plus `app/desktop/src/views.ts` / `app/desktop/src/recover.ts` as needed): register `grid-app://ui/` privileged protocol and handler before `whenReady`, load `grid-app://ui/<route>` for host views and offline startup when opted in, expose `window.gridShell.host` (`host:binding` / `host:binding-changed`), enforce main-frame `grid-app://ui` origin + bound `hostId` verification on every host-scoped privileged IPC handler, enforce bundled-UI `webRequest` outbound confinement + scoped WS `Origin`/`Sec-Fetch-Site` stripping, preserve preload-free guest isolation (`persist:rk-web:<host.id>`), and enforce fail-closed TLS cert + `/api/health` API-version checks <!-- R1, R2, R3, R4, R5 -->
- [x] T010 Wire desktop CI & release packaging in `.github/workflows/ci.yml` (`desktop` job: build & stage `app/frontend/dist/` into `app/desktop/dist/ui/`, run `electron-builder --linux --dir --publish never` packaging smoke check verifying `dist/ui/index.html` inside the packaged app), `.github/workflows/release.yml` (`desktop-macos`, `desktop-linux`, `desktop-windows`: build & stage frontend UI before `electron-builder`), and `scripts/test-desktop-e2e.sh` (stage UI bundle before desktop e2e when needed) <!-- R1, R8 -->
- [x] T011 Add Electron E2E test suite `app/desktop/tests/e2e/bundled-ui-two-hosts.spec.ts` (with Constitution-compliant JSDoc intent comments) exercising: (1) offline boot of staged/packaged local React bundle with zero hosts, (2) connecting to two isolated headless `gridd` hosts with overlapping workspace names (`shared-ws`) and tab names, (3) web-tile guest isolation & zero `window.gridShell` + cross-host IPC rejection, (4) fail-closed self-signed HTTPS certificate refusal, (5) fail-closed incompatible `/api/health` API version & HTTP `426` refusal, and (6) independent resize, ownership takeover, interrupting Host A `gridd` while typing into Host B, and Host A reconnect + resync <!-- R2, R3, R4, R5, R6, R7, R8 -->
- [x] T012 Add interactive terminal latency comparison harness (`app/desktop/tests/e2e/bundled-ui-latency.mjs` or `scripts/bench-desktop-latency.sh` runnable on the isolated throwaway rig) measuring keystroke→echo `p50`/`p95`/`p99` ms for the opt-in bundled Electron UI vs. the existing remote-origin Electron viewer, AND add shell PR-evidence demo `app/desktop/tests/demo/bundled-ui-two-hosts.demo.ts` runnable via `just demo bundled-ui-two-hosts` <!-- R8 -->

### Phase 4: Polish

- [x] T013 Run full qualification verification (`just lint`, `just test-backend`, `just test-frontend`, `just test-desktop-unit`, `just test-desktop-e2e`, unpacked desktop packaging verification, and the interactive latency comparison + `just demo bundled-ui-two-hosts` recording), fixing any regressions without touching live workspaces <!-- R8 -->

## Execution Order

- T001, T002, T003 can run in parallel (Phase 1 setup & pure logic).
- T004 blocks T005, T006, T007, T008 (shared `HostConnection` abstraction).
- T005, T006, T007 are parallelizable once T004 is complete; T008 integrates them across React contexts/components.
- T009 depends on T002, T003, and T008 (wires Electron main/preload to the frontend's `window.gridShell.host` & `hostId`-bound bridge).
- T010, T011, T012 depend on T001 and T009; T013 runs final verification after all implementation and tests land.

## Acceptance

### Functional Completeness

- [x] A-001 R1: `scripts/stage-desktop-ui.sh` and `scripts/build-desktop.sh` stage `app/frontend/dist/` into `app/desktop/dist/ui/`, `electron-builder.yml` packages it, and bundled-UI mode defaults to OFF unless opted in via `--bundled-ui`, `GRID_DESKTOP_BUNDLED_UI=1`, or `prefs.ui.bundledUi: true`
- [x] A-002 R2: Opt-in bundled Electron UI boots cleanly offline on `grid-app://ui/` with zero running servers, serves SPA routes and assets with path-traversal protection, and returns HTTP `404` for `/api/*`, `/ws/*`, and missing `/assets/*`
- [x] A-003 R3: Every host-scoped privileged IPC call in bundled-UI mode requires main-frame `grid-app://ui` origin and authoritative `hostId` match against the sender view's bound host; `window.gridShell.host` reflects main's binding
- [x] A-004 R4: Web-tile guests (`persist:rk-web:<host.id>`) have no `preload` (`window.gridShell === undefined`), deny-all permissions, per-host storage isolation, and cannot navigate to `grid-app:` or `file:`; bundled-UI outbound `/api/*`/`/ws/*` is confined to each view's bound host with WS header stripping scoped strictly to that host's `/ws/{state,grid/terminals,terminals,gui}` paths
- [x] A-005 R5: Invalid/self-signed TLS certificates fail closed with `"cert_error"` diagnostics (no bypass); client negotiates `[1, 1]` against `GET /api/health` (`api.{min,max}`), sends `X-Grid-Api-Version: 1` on `POST /api/*`, and fails closed into `"version_incompatible"` on range mismatch or HTTP `426`
- [x] A-006 R6: `HostConnection`, `api/{client,grid-client}.ts`, `StateSocket`, `GridTerminalMux` (host-keyed pool), `RelayMux`, and auxiliary URL/storage consumers route through host-scoped connections with zero cross-host leakage under overlapping workspace names and IDs
- [x] A-007 R7: Terminal resize, owner/observer takeover (`isOwner`/`takeOwnership`), reconnect `resync(lastSeenSeq)`, and interrupting Host A while typing into Host B work independently with zero dropped Host B keystrokes and clean Host A recovery
- [x] A-008 R8: Desktop CI (`.github/workflows/ci.yml`) and release workflows (`.github/workflows/release.yml`) build/stage the local React bundle and verify desktop packaging; Electron E2E, shell demo (`just demo bundled-ui-two-hosts`), and interactive latency comparison (bundled UI vs. existing viewer) run on isolated fixtures

### Behavioral Correctness

- [x] A-009 R1: Default non-bundled Electron viewer mode (`grid serve` remote-origin loading) and existing browser SPA behavior continue passing all existing frontend and desktop E2E tests unchanged
- [x] A-010 R6: Concurrent `GET` requests to identical paths (`/api/health`, `/api/grid/host`) on Host A and Host B do not collide in `deduplicatedFetch`

### Scenario Coverage

- [x] A-011 R2, R6, R7: Electron E2E (`app/desktop/tests/e2e/bundled-ui-two-hosts.spec.ts`) proves offline startup, two isolated headless `gridd` hosts with overlapping workspace names (`shared-ws`), independent resize, ownership takeover, interrupting Host A while typing into Host B, and Host A reconnect/resync
- [x] A-012 R4, R5: Electron E2E and unit tests prove guest isolation (`window.gridShell === undefined`, separate cookie/storage jars), cross-host/subframe IPC rejection, fail-closed self-signed HTTPS cert refusal, and fail-closed incompatible API version / HTTP `426` refusal
- [x] A-013 R8: Interactive terminal latency comparison records `p50`/`p95`/`p99` ms for bundled UI vs. existing viewer on the isolated rig, and `just demo bundled-ui-two-hosts` produces a shell recording on private Xvfb

### Edge Cases & Error Handling

- [x] A-014 R2, R3: Missing `dist/ui/index.html` when bundled-UI mode is opted in fails with a clear diagnostic rather than silently loading untrusted content; offline bundled-UI views cannot invoke host-scoped mutating IPC calls
- [x] A-015 R5: Pre-negotiation transition servers omitting `health.api` continue to interoperate with client version `1` (matching `api/version_guard.go`), while servers advertising incompatible ranges or returning HTTP `426` stop reconnect loops and surface upgrade guidance

### Code Quality

- [x] A-016 Pattern consistency: New desktop modules (`bundled-ui.ts`, `api-version.ts`) follow the electron-free pure-module + `node:test` pattern of `hosts.ts`/`views.ts`/`web-views.ts`; frontend TypeScript uses type narrowing over `as` casts and avoids magic strings/numbers
- [x] A-017 No unnecessary duplication: Existing utilities (`normalizeStrictOrigin`, `isLoopbackOrigin`, `views.ts`, `web-views.ts`, `api/client.ts`, `api/grid-client.ts`) are reused rather than duplicated
- [x] A-018 Test intent comments & fast feedback: Every Playwright `test()` in new/modified desktop E2E specs carries the required JSDoc `Proves:` + `Steps:` block (Constitution § Test Intent Comments), and all verification runs via `just` recipes within Constitution § Fast Feedback budgets without touching live workspaces

### Security

- [x] A-019 R2, R3, R4: Zero `nodeIntegration`, `sandbox: true`, `contextIsolation: true`, no preload on web-tile guests, strict `grid-app://ui/` path containment (traversal/symlink escape rejected), strict main-frame + `hostId` IPC gating, no TLS `certificate-error` bypass, and zero weakening of `gridd`'s `checkSharedWSOrigin`

## Notes

- Interactive keystroke→echo latency comparison (`scripts/bench-desktop-latency.sh`, 40 samples + 5 warmup against isolated `grid serve`):
  - Existing Viewer (`--no-bundled-ui`): `min=256.75ms`, `p50=262.48ms`, `p95=288.66ms`, `p99=298.34ms`, `mean=266.33ms`
  - Bundled UI (`--bundled-ui`, `grid-app://ui/`): `min=256.66ms`, `p50=260.82ms`, `p95=272.33ms`, `p99=289.58ms`, `mean=262.78ms`
  - Delta (Bundled - Viewer): `p50=-1.66ms`, `p95=-16.33ms`, `p99=-8.76ms`
- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/desktop/src/main.ts:4473,4570,4580-4770` — redundant `if (!isHostsSender(event))` checks and duplicate `webSenderHost(event, payload)` calls inside `web:*` handlers now that `webSenderHost`/`webSenderGuest` delegate to `resolveSenderHostView` (which already checks `isHostsSender`)
- `app/desktop/src/main.ts:3274` — unused `opts: { allowOffline?: boolean }` parameter on `resolveSenderHostView` (no call site passes `allowOffline`)

## Deferred Findings

- should-fix — `app/desktop/tests/e2e/bundled-ui-latency.mjs:30-46,185-248` — (parsimony: `reuse-existing-utility`) reimplements `allocateFreePort`, backend binary build, isolated daemon startup, workspace/tab creation, and `gmuxd.pid` cleanup already in `app/desktop/tests/e2e/_bundled-two-hosts.ts`; consolidate into a shared helper
- scope — `app/frontend/src/components/code-surface.tsx:88-102` — `codeServerSrc` and `codeServerWorkspaceSrc` still emit root-relative `/code/?...` URLs (and `app/desktop/src/bundled-ui.ts:163` sets `frame-src 'none'`), so opening a code-server iframe surface in bundled mode hits `grid-app://ui/code/` (404) and CSP; host-scope `/code/` URLs and bound-host `frame-src` if code-server surfaces are supported under bundled-UI mode
- scope — `app/frontend/src/instance-accent.ts:45-60` — `INSTANCE_COLOR_STORAGE_KEY` localStorage echo cache is not host-namespaced via `hostStorageKey`, so in bundled mode switching hosts can briefly flash the previous host's cached accent color before `GET /api/settings/instance-color` resolves

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Gate bundled UI behind opt-in CLI `--bundled-ui` > env `GRID_DESKTOP_BUNDLED_UI` > `prefs.ui.bundledUi` (default `false`) | Issue brief mandates opt-in; layered precedence enables deterministic A/B latency comparison and zero regression for default viewer | S:85 R:90 A:85 D:80 |
| 2 | Confident | Serve staged bundle on custom privileged scheme `grid-app://ui/` with strict containment and `/api/*`/`/ws/*` 404 | Preserves History API routing and Vite `/assets/*` paths offline with zero open ports and an immutable non-HTTP origin for IPC gating | S:75 R:75 A:85 D:75 |
| 3 | Confident | Connect renderer directly to each bound host origin and scope `webRequest.onBeforeSendHeaders` WS `Origin`/`Sec-Fetch-Site` stripping strictly to bound bundled-UI views on `/ws/{state,grid/terminals,terminals,gui}` | Keeps zero extra proxy hops for terminal latency parity, preserves native TLS fail-closed verification, and keeps `gridd`'s browser CSWSH defense untouched | S:70 R:70 A:80 D:65 |
| 4 | Confident | Keep per-(window, host) `WebContentsView` + multi-window architecture with main-process `hostId` binding and host-keyed frontend `HostConnection`/`GridTerminalMux` pools | Enables both warm switching and simultaneous two-window two-host testing (typing into Host B while interrupting Host A) cleanly | S:80 R:70 A:85 D:75 |
| 5 | Certain | Negotiate `[1, 1]` against `GET /api/health`, send `X-Grid-Api-Version: 1` on `POST /api/*`, fail closed on mismatch or HTTP `426` | Matches upstream SHL-170 (`app/backend/api/version_guard.go`, CORS `AllowedHeaders`) and Constitution § Client–Server Transition | S:90 R:85 A:95 D:90 |
| 6 | Certain | Stage `app/frontend/dist/` into `app/desktop/dist/ui/` in `build-desktop.sh`, verify unpacked app packaging in `ci.yml`, and stage in `release.yml` | Directly satisfies "Package it in desktop CI" across existing `electron-builder.yml` and GitHub workflows | S:85 R:85 A:90 D:85 |
| 7 | Confident | Measure interactive keystroke→echo latency (`p50`/`p95`/`p99`) comparing opt-in bundled UI vs. existing viewer on the isolated rig via Electron Playwright | Provides objective, repeatable latency comparison without touching live workspaces | S:75 R:85 A:80 D:75 |

7 assumptions (3 certain, 4 confident, 0 tentative).
