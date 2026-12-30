# Plan: Complete Desktop Navigation, Resources and Recovery (SHL-175)

**Change**: 261230-6nde-desktop-navigation-resources-recovery
**Intake**: `intake.md`

## Requirements

### Desktop Shell: Default Packaged UI & Resource Routing

#### R1: Default Packaged UI Activation With Fallback
The desktop shell SHALL default `prefs.ui.bundledUi` (`DEFAULT_BUNDLED_UI`) to `true` when the staged bundle (`dist/ui/index.html`) is present, preserving layered override precedence (`--bundled-ui` / `--no-bundled-ui` > `GRID_DESKTOP_BUNDLED_UI` > `prefs.ui.bundledUi`). When `dist/ui/index.html` is absent and bundled mode was NOT explicitly forced via CLI/env, the shell SHALL degrade gracefully to viewer mode rather than crashing.

- **GIVEN** a packaged `Grid.app` containing `dist/ui/index.html` and no `--no-bundled-ui` flag
- **WHEN** `Grid.app` launches cold with no local daemon and no saved hosts
- **THEN** it starts in bundled UI mode (`grid-app://ui/`), renders the offline recovery screen, and makes zero network or local CLI calls

- **GIVEN** `--no-bundled-ui` or `GRID_DESKTOP_BUNDLED_UI=0` is supplied
- **WHEN** `Grid.app` launches
- **THEN** viewer mode runs as the explicit fallback

#### R2: Host-Scoped Resource Routing (Code-Server, Previews, Evaluation Links, GUI, Guest Tiles)
In bundled UI mode (`grid-app://ui/`), the frontend and desktop shell MUST route all host-served resources against the active bound host origin (`resolveHostHttpUrl` / `resolveHostWsUrl`):
1. `CodeSurface` (`/code/?workspace=...`, `/code/?folder=...`) and `GridVSCodeSurface` MUST resolve `/code/...` against the bound host origin, and `bundledUiCspHeader` MUST allow bound-host frames (`frame-src http: https:` on bound host views, `frame-src 'none'` on offline views) strictly confined per view by main-process `webRequest.onBeforeRequest` to `host.url` and `host.canonicalUrl`.
2. `ArtifactPreviewModal`, `plan-artifacts.ts`, `GridWebviewSurface`, and `terminal-links.ts` MUST resolve host-relative preview and evaluation paths (`/present/*`, `/files/*`, `/proxy/*`, `/api/plans/{id}/artifacts/*`) against the bound host origin for both embedded previews (`<iframe>` / native guest) and external open links (`window.open` / `Open in new tab`).
3. `GridGUISurface` / `GuiSurface` MUST route `/ws/gui/*` and `/api/gui/*` against the bound host origin with scoped WS `Origin`/`Sec-Fetch-Site` stripping intact.
4. Remaining `window.location.origin` / `window.location.href` consumers (`settings-linear-auth.tsx` OAuth `postMessage` origin check, `top-bar.tsx` reload fetch, `grid-surface-state-overlay.tsx`, `settings-remote-panel.tsx`, `settings-dialog.tsx`, `grid-workspace-page.tsx`) MUST resolve against the bound `HostConnection` in bundled mode.

- **GIVEN** a bundled-UI window connected to headless `gridd` Host A
- **WHEN** the user opens a VS Code surface (`/code/`), a GUI surface (`/ws/gui/host`), a web tile (`/proxy/{port}/`), a `/present/` preview, or a plan evaluation artifact (`/api/plans/{id}/artifacts/...`)
- **THEN** every request targets Host A's bound origin and renders successfully without hitting `grid-app://ui/` blocked virtual paths

- **GIVEN** a bundled-UI view bound to Host A attempts to embed an iframe from Host B or an arbitrary external origin
- **WHEN** `webRequest.onBeforeRequest` evaluates the subframe request
- **THEN** main process cancels the request fail-closed

### Desktop Shell: App-Owned SSH Tunnels

#### R3: Standalone OpenSSH Tunnel Lifecycle Without Local CLI or `gridd`
The desktop shell MUST provide an electron-free SSH tunnel manager (`app/desktop/src/ssh-tunnel.ts`) wired into `main.ts`, `hosts.ts`, `preload.ts`, and the host-add/recovery/settings UIs so a user on a clean Mac with only `Grid.app` installed can add and operate a remote VM over an SSH tunnel without any local `grid` CLI or `gridd`.
1. Tunnels MUST spawn system `ssh` via `child_process.spawn` with explicit argv slices (never shell strings — Constitution I): `-N -T -o BatchMode=yes -o ExitOnForwardFailure=yes -o ServerAliveInterval=15 -o ServerAliveCountMax=3 -o ConnectTimeout=10 [-p <sshPort>] [-i <identityFile>] -L 127.0.0.1:<localPort>:127.0.0.1:<remotePort> -- <target>`.
2. Tunnel input validation MUST reject leading `-`, whitespace, control chars, shell metacharacters, and invalid ports, and MUST never accept or persist passwords, passphrases, or tokens.
3. Errors MUST classify actionable SSH prerequisites (`ssh_missing`, `host_key_failed`, `auth_failed`, `forward_failed`, `connection_refused`) and never bypass `known_hosts` verification.
4. Tunnel configuration (`sshTunnel?: SshTunnelConfig`) MUST live strictly in desktop-only `<userData>/hosts.json` (never exported to `~/.config/grid/hosts.yaml`), and `webProxyModeFor` MUST classify SSH-tunneled hosts as remote (`proxy` / `legacy`, never `direct`) so guest tiles resolve `localhost:<port>` on the remote VM.
5. Closing or quitting `Grid.app` MUST tear down local `ssh` child processes cleanly while leaving remote VM `gridd` and `gmuxd` terminal/agent processes running uninterrupted.

- **GIVEN** a clean environment with no `grid` or `gridd` binary on `PATH`
- **WHEN** the user adds and connects an SSH-tunneled remote VM host
- **THEN** `Grid.app` opens a loopback SSH tunnel, negotiates `/api/health`, routes terminals and web-tile guests through the remote host, and leaves remote `gmuxd` sessions alive after `Grid.app` quits

### Desktop Shell & Frontend: Navigation, Preferences, Deep Links, History & Popouts

#### R4: Per-Host Storage Isolation, Preserved Selection, Deep Links, History & Pure-Grid Popouts
1. Per-host `localStorage` keys (`INSTANCE_COLOR_STORAGE_KEY` in `instance-accent.ts`, `COMPOSE_DRAFTS_STORAGE_KEY` and `COMPOSE_SENT_HISTORY_STORAGE_KEY` in `compose-draft-store.ts`, `PALETTE_MRU_KEY` in `palette/mru.ts`, and per-host selected server/workspace caches in `session-context.tsx`) MUST be namespaced via `hostStorageKey(...)` in bundled mode so host switches and reconnects never leak colors, compose drafts/input, or history across hosts.
2. App-wide preferences (`<userData>/prefs.json`) and per-window host selection (`windows.json`, `lastPath`) MUST persist across host switches and restarts, and reconnecting a disconnected host MUST restore its selected workspace/tab route.
3. An electron-free deep-link parser (`app/desktop/src/deep-link.ts`) wired into `main.ts` (`open-url`, `second-instance`, notification clicks, and canonical URL jumps) MUST route validated `grid://` and canonical HTTPS workspace/tab/settings URLs to the matching host view and SPA route in bundled mode without dropping query params or accepting unsafe/unregistered targets.
4. `app/desktop/src/popout.ts` `parsePopoutPayload` MUST validate pure-Grid workspace popout routes (`/workspace/<ws>[/<tab>]?pop=...`) alongside legacy `/<server>/<window>?pop=...`, preserving popout dedupe, `stripPopParam` on New Window, and cross-window native web-tile guest adoption in bundled mode.

- **GIVEN** Host A and Host B share identical workspace slugs and tab names in bundled mode
- **WHEN** the user types a compose draft, sets an accent color, and switches between Host A and Host B (or disconnects and reconnects Host A)
- **THEN** Host A's draft, sent history, accent echo, and navigation history never appear on Host B, and Host A restores its selected workspace on reconnect

- **GIVEN** a bundled-UI workspace tab `/workspace/ws_1/tab_1` with a web-tile guest
- **WHEN** the user triggers `shell:popout` with `/workspace/ws_1/tab_1?pop=web`
- **THEN** a same-host bundled popout window opens, deduplicates repeat popout calls, and adopts the live web-tile guest across windows

### Desktop Shell: Local Server Controls & Clean-Mac Graceful Absence

#### R5: Offline Local Server Controls (Supervised `gridd` + Legacy Fallback) & Missing-Install Grace
1. `app/desktop/src/local-daemon.ts` and `main.ts` MUST detect and control OS-supervised `gridd` (`grid daemon supervise status --json`, `start`, `stop`, `restart`, `diagnose --json`) when registered, falling back to legacy `grid daemon` when supervision is not registered.
2. Local service controls MUST work while the local HTTP API is completely down (never relying on `GET /api/*`), surfacing offline diagnostics (such as `server_down_engines_alive`) when available.
3. When neither `grid` nor `gridd` is installed locally (clean Mac), `Grid.app` MUST treat local server controls as optional, suppress broken actions/errors, and never invoke `grid`/`gridd` for remote host operations.

- **GIVEN** a local host with supervised `gridd` stopped (`server_down_engines_alive`) so local `/api/health` fails
- **WHEN** the user invokes Start/Restart from the Local Server menu or bundled recovery screen
- **THEN** `Grid.app` invokes `grid daemon supervise start|restart`, waits for `/api/health`, and reconnects the local host view

- **GIVEN** a clean Mac with no `grid` or `gridd` binary installed
- **WHEN** `Grid.app` launches and operates remote hosts
- **THEN** no local daemon error blocks startup or menus, and zero `grid`/`gridd` subprocesses are spawned for remote operations

### Desktop Shell & Frontend: Offline Recovery, Login Recovery & Guest/Window Isolation

#### R6: Login (`401`) Recovery, Disconnected/Removed Host Recovery & Strict Isolation
1. `HostConnection` (`app/frontend/src/lib/host-connection.ts`) MUST add `status: "auth_required"` on HTTP `401 Unauthorized` responses (from `connectToBoundHost` or `hostFetch`) and maintain a strictly in-memory, host-scoped bearer token store (`setHostAuthToken` / `clearHostAuthToken`) NEVER written to `hosts.yaml`, `hosts.json`, `localStorage`, or logs, and NEVER sent to other host origins or web-tile guest partitions.
2. Main-process `webRequest.onBeforeSendHeaders` (via host-scoped IPC `host:set-auth-token`) MUST attach the host's in-memory `Authorization: Bearer <token>` header to that bound view's HTTP/WS requests targeting that host's origin only.
3. `BundledHostStatus` (`app/frontend/src/components/desktop-shell/bundled-host-status.tsx`) MUST provide actionable recovery for `offline`, `disconnected`, `auth_required`, `cert_error`, and `version_incompatible` states: Direct URL or SSH tunnel add/edit, Retry/Reconnect, masked Login/Token entry (clearing DOM state on submit), local server Start/Restart (when local & installed), Switch Host, and confirmed Remove Host.
4. A disconnected, auth-failed, or removed host MUST leave all other hosts, windows, terminals, and isolated web-tile guests (`persist:rk-web:<host.id>`, preload-free) unaffected.

- **GIVEN** Host A requires `GRID_API_TOKEN` (`401 Unauthorized`) while Host B is connected in another window
- **WHEN** Host A transitions to `auth_required` and the user enters the token in `BundledHostStatus`
- **THEN** Host A authenticates and restores its workspace, Host B never receives Host A's token or disconnects, no guest tile can access the token, and `hosts.yaml` remains credential-free

### Shared Hosts Registry: Concurrent Sync & CLI Isolation

#### R7: Cross-Process `hosts.yaml` Locking & Two-Way Sync Without Local Daemon
1. Both Go `internal/hosts` (`app/backend/internal/hosts/store.go`) and Desktop Shell (`app/desktop/src/hosts-yaml.ts`) MUST coordinate mutations to `~/.config/grid/hosts.yaml` (and `GRID_CONFIG_DIR`) using an atomic sidecar lock directory (`<hostsPath>.wlock` created via `mkdir`/`mkdirSync` with owner `{pid, ts}` stale-lock recovery and bounded 5s wait / 25ms poll), acquired in Go alongside its existing `fsatomic.AcquireLock(path + ".lock")` for backward compatibility.
2. Two-way add, edit, rename, and remove between `grid hosts` CLI and `Grid.app` MUST work with zero local daemon running, preserve concurrent changes, preserve `default_host` and `canonical_url` plus desktop-only `lastPath`/`accentColor`/`sshTunnel`/`windows.json`, reject forbidden credential keys and URL userinfo, and NEVER let Desktop host browsing retarget CLI `default_host`.

- **GIVEN** no local `gridd` or `grid serve` is running and `default_host: alpha` is set in `hosts.yaml`
- **WHEN** `grid hosts` CLI and Desktop Shell perform concurrent add/edit/rename/remove operations and the user browses Host Beta in `Grid.app`
- **THEN** zero updates are lost, `default_host` stays `alpha` (updated only on explicit rename/removal of `alpha`), desktop-only metadata survives intact, and CLI commands still target `alpha`

### Standalone Desktop Distribution & Independent Compatibility

#### R8: CLI-Free Standalone Install/Update Path & Older-Server Compatibility
1. `app/desktop/src/update-check.ts` and `main.ts` MUST support standalone update checking without the `grid` CLI by querying GitHub Releases (`https://api.github.com/repos/shllai/grid/releases/latest`, overridable via `GRID_DESKTOP_UPDATE_URL` for isolated tests, 1h throttle, semver comparison against `app.getVersion()`) and selecting the platform asset (`grid-desktop-<version>-<arch>.{dmg,AppImage,exe}`).
2. When `grid` CLI is absent, clicking the update menu item MUST open the validated GitHub Release download URL via `shell.openExternal` rather than spawning a missing `grid` binary; when `grid` CLI is present, existing `grid desktop update` delegation remains available.
3. `docs/site/install.md` MUST document standalone desktop installation (DMG/AppImage/installer without CLI), standalone CLI-free updates, and SSH tunnel prerequisites.
4. Packaged `Grid.app` (`api` `[1, 1]`) MUST connect cleanly to a compatible older server (older `version` string or legacy pre-negotiation `/api/health` omitting `api`) while keeping other windows connected.

- **GIVEN** a clean Mac with no `grid` binary installed and a newer release advertised by the GitHub Releases endpoint
- **WHEN** `Grid.app` checks for updates and the user triggers the update menu item
- **THEN** the update menu shows the newer version and opens the validated standalone asset download URL without invoking `grid`

### Design Decisions

#### Cross-Process Atomic `.wlock` Directory Lock Alongside `hosts.yaml.lock`
**Decision**: Serialize `hosts.yaml` writes across Go (`internal/hosts.Update`) and Electron (`app/desktop/src/hosts-yaml.ts`) using an atomic `mkdir` sidecar (`<hostsPath>.wlock` containing owner `{pid, ts}` metadata for stale-lock reaping), acquired inside Go alongside its existing `syscall.Flock` on `<hostsPath>.lock`.
**Why**: `app/desktop` deliberately carries zero runtime dependencies (`npmRebuild: false`) so native C++ `flock` addons are ruled out, and macOS ships no `flock(1)` CLI. POSIX `mkdir` is strictly atomic across Go and Node on macOS, Linux, and Windows, and keeping `flock` on `.lock` preserves full compatibility with older Go binaries.
**Rejected**: Bare unlocked rename on Desktop (loses concurrent CLI updates); shelling out to `flock(1)` (missing on macOS); adding a native Node addon (breaks `npmRebuild: false` and cross-platform packaging).
*Introduced by*: 261230-6nde-desktop-navigation-resources-recovery

#### Desktop-Only OpenSSH Tunnel Storage & Remote Guest Proxy Classification
**Decision**: Store SSH tunnel definitions (`sshTunnel: { target, remotePort, sshPort?, identityFile? }`) exclusively in `<userData>/hosts.json` (never in `~/.config/grid/hosts.yaml`), spawn system OpenSSH `ssh` with `BatchMode=yes` and explicit argv slices on an ephemeral `127.0.0.1` port, and classify tunneled hosts as remote (`proxy`/`legacy`) in `webProxyModeFor`.
**Why**: Keeps `~/.config/grid/hosts.yaml` free of ephemeral loopback ports and credentials, needs zero local `grid` CLI or `gridd` on a clean Mac, enforces Constitution I (no shell strings) and strict `known_hosts` verification, and ensures web-tile guests accessing `localhost:<port>` tunnel to the remote VM instead of the user's Mac.
**Rejected**: Writing SSH tunnel metadata into `hosts.yaml` (breaks Go schema v1 and mixes transport config into shared HTTP origin registry); treating tunneled `127.0.0.1:<port>` as `direct` (web tiles would hit the local Mac instead of the remote VM).
*Introduced by*: 261230-6nde-desktop-navigation-resources-recovery

#### Per-View Main-Process `webRequest` Confinement Backing Bound-Host `frame-src` CSP
**Decision**: Set `frame-src http: https:` in `bundledUiCspHeader()` only for bound host views (keeping `frame-src 'none'` for offline views) and enforce exact per-view origin confinement (`host.url` / `host.canonicalUrl`) for all requests including subframes in `session.defaultSession.webRequest.onBeforeRequest`.
**Why**: Allows `/code/` (`CodeSurface`) and `/present/` / `/files/` / `/proxy/` / `/api/plans/*/artifacts/*` (`ArtifactPreviewModal`) iframes to load cleanly from the bound host while guaranteeing fail-closed isolation against cross-host or arbitrary external frame embeds.
**Rejected**: Allowing arbitrary external `frame-src` without main-process confinement (cross-host leakage risk); proxying all `/code/` assets through `grid-app://ui/` (breaks code-server IndexedDB origin identity and adds an unnecessary reverse proxy inside Electron).
*Introduced by*: 261230-6nde-desktop-navigation-resources-recovery

#### Strictly In-Memory Host-Scoped Auth Tokens for `401` Login Recovery
**Decision**: Store user-entered bearer tokens for `401 Unauthorized` hosts solely in memory keyed by `hostId` (both renderer `HostConnection` and main-process `webRequest.onBeforeSendHeaders` scoped to that bound view's origin), never writing tokens to `hosts.yaml`, `hosts.json`, or `localStorage`.
**Why**: Guarantees credentials never leak into shared dotfiles/registries, other host views, or web-tile guest partitions while enabling full login recovery against `GRID_API_TOKEN`-protected headless servers.
**Rejected**: Persisting bearer tokens in `hosts.yaml` (explicitly prohibited by SHL-175 and `FORBIDDEN_CREDENTIAL_KEYS`) or `localStorage` (accessible to any script on `grid-app://ui`).
*Introduced by*: 261230-6nde-desktop-navigation-resources-recovery

## Tasks

### Phase 1: Core Pure Modules & Cross-Process Locking

- [x] T001 Implement cross-process atomic `.wlock` directory locking with owner metadata and stale-lock recovery in `app/desktop/src/hosts-yaml.ts` and `app/backend/internal/hosts/store.go` (alongside existing `flock` in Go), with unit tests in `app/desktop/src/hosts-yaml.test.ts` and `app/backend/internal/hosts/store_test.go` <!-- R7 -->
- [x] T002 [P] Create electron-free `app/desktop/src/ssh-tunnel.ts` (strict config validation, explicit OpenSSH argv builder, error classification, ephemeral port allocation, tunnel process lifecycle & graceful teardown) and unit tests in `app/desktop/src/ssh-tunnel.test.ts` <!-- R3 -->
- [x] T003 [P] Create electron-free `app/desktop/src/deep-link.ts` (`grid://` and canonical HTTPS workspace/tab/settings URL parsing, validation, and host matching) and unit tests in `app/desktop/src/deep-link.test.ts` <!-- R4 -->
- [x] T004 [P] Update `app/desktop/src/popout.ts` (`parsePopoutPayload` accepting pure-Grid `/workspace/<ws>[/<tab>]?pop=...` routes alongside legacy `/<server>/<window>?pop=...`) and `app/desktop/src/web-proxy.ts` (`webProxyModeFor` treating `sshTunnel` hosts as remote) with unit tests in `app/desktop/src/popout.test.ts` and `app/desktop/src/web-proxy.test.ts` <!-- R3, R4 -->
- [x] T005 [P] Update `app/desktop/src/local-daemon.ts` (supervised `gridd` `grid daemon supervise status|diagnose` parsers + action args + graceful absent-install menu model) and `app/desktop/src/update-check.ts` (direct GitHub Releases JSON parser, semver comparator, platform asset selector, CLI-free update menu model) with unit tests in `app/desktop/src/local-daemon.test.ts` and `app/desktop/src/update-check.test.ts` <!-- R5, R8 -->

### Phase 2: Desktop Shell Main Process, Host Store, Preload & Welcome Wiring

- [x] T006 Update `app/desktop/src/prefs.ts` (`DEFAULT_BUNDLED_UI = true`), `app/desktop/src/bundled-ui.ts` (bound-host `frame-src` CSP vs offline `frame-src 'none'`, graceful unstaged fallback helper, auth-token header helper), and `app/desktop/src/hosts.ts` (additive desktop-only `sshTunnel` field, `isDirectRemoteEntry` excluding tunneled hosts, `addSshHost` / `setHostSshTunnel`) with unit tests in `app/desktop/src/prefs.test.ts`, `app/desktop/src/bundled-ui.test.ts`, and `app/desktop/src/hosts.test.ts` <!-- R1, R2, R3 -->
- [x] T007 Wire `app/desktop/src/main.ts`, `app/desktop/src/preload.ts`, `app/desktop/src/menu.ts`, and `app/desktop/src/welcome/welcome.{html,ts}` for: default bundled UI with unstaged fallback, per-view `webRequest` subframe confinement & host-scoped in-memory `Authorization: Bearer` injection (`host:set-auth-token`), SSH tunnel lifecycle + IPC (`hosts:add-ssh`, `hosts:update-ssh`, `hosts:reconnect-tunnel`, `hosts:test-ssh`, clean teardown on quit), `grid://` & canonical deep links (`open-url`, `second-instance`, notification clicks), pure-Grid bundled popouts, supervised `gridd` offline local controls & clean-Mac optional menu handling, and CLI-free standalone GitHub Releases update check & download (`GRID_DESKTOP_UPDATE_URL`) <!-- R1, R2, R3, R4, R5, R6, R8 -->

### Phase 3: Frontend Resource Routing, Auth Recovery & Per-Host Isolation

- [x] T008 Update `app/frontend/src/lib/host-connection.ts` (`auth_required` status on HTTP `401`, strictly in-memory per-host auth token store synced with main via `window.gridShell.host.setAuthToken`, cleared on host removal/sign-out) and `app/frontend/src/lib/shell.ts` (typed bridge methods for SSH tunnel add/edit/reconnect/test, auth token, local daemon controls) with unit tests in `app/frontend/src/lib/host-connection.test.ts` and `app/frontend/src/lib/shell.test.ts` <!-- R3, R6 -->
- [x] T009 [P] Route host-served resources in bundled mode across `app/frontend/src/components/code-surface.tsx`, `app/frontend/src/components/grid/surfaces/grid-vscode-surface.tsx`, `app/frontend/src/components/plan/artifact-preview-modal.tsx`, `app/frontend/src/components/grid/surfaces/grid-webview-surface.tsx`, `app/frontend/src/components/grid/surfaces/grid-surface-state-overlay.tsx`, `app/frontend/src/components/settings-linear-auth.tsx`, `app/frontend/src/components/top-bar.tsx`, `app/frontend/src/components/settings-remote-panel.tsx`, `app/frontend/src/components/settings-dialog.tsx`, and `app/frontend/src/components/grid/grid-workspace-page.tsx`, with unit tests <!-- R2 -->
- [x] T010 [P] Namespace per-host `localStorage` keys via `hostStorageKey` in `app/frontend/src/instance-accent.ts`, `app/frontend/src/lib/compose-draft-store.ts`, `app/frontend/src/lib/palette/mru.ts`, and `app/frontend/src/contexts/session-context.tsx`, with unit tests verifying zero cross-host color/draft/history leakage <!-- R4 -->
- [x] T011 Expand `app/frontend/src/components/desktop-shell/bundled-host-status.tsx` and `app/frontend/src/components/settings-remote-panel.tsx` for full bundled recovery and standalone host management: direct URL + SSH tunnel add/edit forms with inline SSH prerequisite hints, `auth_required` masked login/token recovery form, disconnected Retry/Reconnect/Edit/Remove actions, and optional local server Start/Restart/Diagnose controls (hidden/non-blocking when uninstalled), with unit tests in `app/frontend/src/components/desktop-shell/bundled-host-status.test.tsx` <!-- R3, R5, R6 -->

### Phase 4: E2E Verification, Shell Demo Evidence & Standalone Documentation

- [x] T012 Add comprehensive isolated Electron E2E coverage in `app/desktop/tests/e2e/` (following Constitution § Test Intent Comments) exercising: clean-Mac cold start without local daemon/CLI, direct VM + SSH tunnel connectivity, code-server/guest-tiles/GUI/previews/evaluation-links routing, guest isolation, host selection/prefs/deep-links/history/pure-Grid popouts, `401` login recovery without credential leakage, disconnected & removed host recovery with remaining windows uninterrupted and reconnect workspace restoration, local supervised `gridd` controls while local API is down, two-way concurrent `hosts.yaml` sync with Go `grid hosts` CLI and `default_host` isolation, standalone CLI-free update check + compatible older server, and continued remote VM `gmuxd` activity after app exit <!-- R1, R2, R3, R4, R5, R6, R7, R8 -->
- [x] T013 [P] Add shell PR-evidence demo spec under `app/desktop/tests/demo/desktop-nav-resources-recovery.demo.ts`, update `app/desktop/electron-builder.yml` (`protocols` for `grid://`) and `docs/site/install.md` (standalone desktop install, CLI-free update path, SSH tunnel prerequisites), and run full verification (`just lint`, `just test-backend-race`, `just test-frontend`, `just test-desktop`, `just test-desktop-e2e`, and `just demo desktop-nav-resources-recovery`) <!-- R1, R2, R3, R4, R5, R6, R7, R8 -->

## Execution Order

- T001–T005 are independent pure modules and can run in parallel.
- T006 depends on T002 and T004; T007 depends on T001–T006.
- T008 depends on T007's preload contract; T009 and T010 are independent and can run alongside T008; T011 depends on T008.
- T012 and T013 depend on T007–T011.

## Acceptance

### Functional Completeness

- [x] A-001 R1: Packaged `Grid.app` defaults to bundled UI (`grid-app://ui/`) when `dist/ui/index.html` is staged, boots cleanly offline with no local daemon, honors `--no-bundled-ui` / `GRID_DESKTOP_BUNDLED_UI=0` / `prefs.ui.bundledUi: false`, and falls back gracefully when unstaged
- [x] A-002 R2: Code-server (`/code/`), guest tiles, GUI (`/ws/gui/*`), previews (`/present/*`, `/proxy/*`, `/files/*`), evaluation links (`/api/plans/{id}/artifacts/*`), and Linear OAuth `postMessage` all route to the bound host origin in bundled mode
- [x] A-003 R3: Standalone desktop SSH tunnel manager (`ssh-tunnel.ts`) adds, connects, reconnects, edits, and tears down OpenSSH local port forwards without invoking `grid` or `gridd`, routes tunneled guest tiles in remote `proxy` mode, keeps tunnel config out of `hosts.yaml`, and leaves remote VM `gmuxd` sessions running after app exit
- [x] A-004 R4: Host selection (`windows.json`), app prefs (`prefs.json`), `grid://` and canonical deep links (`deep-link.ts`), per-view navigation history, pure-Grid `/workspace/<ws>[/<tab>]?pop=...` popouts (with guest adoption), and host-scoped `localStorage` (`instance-accent`, compose drafts/history, palette MRU) are preserved without cross-host leakage
- [x] A-005 R5: Local server controls detect and control OS-supervised `gridd` (`grid daemon supervise`) with legacy `grid daemon` fallback while the local HTTP API is down, and degrade optionally/gracefully on a clean Mac with no local `grid` or `gridd`
- [x] A-006 R6: `HostConnection` and `BundledHostStatus` handle `offline`, `disconnected`, `auth_required` (`401` login/token recovery), `cert_error`, and `version_incompatible`, keeping remaining hosts/windows connected and restoring the selected workspace on reconnect
- [x] A-007 R7: Cross-process `.wlock` directory locking coordinates Go `internal/hosts` and Desktop `hosts-yaml.ts` for concurrent two-way add/edit/rename/remove with no local daemon, preserving `default_host`, existing entries, canonical URLs, and desktop-only metadata while browsing hosts never retargets CLI commands
- [x] A-008 R8: Standalone desktop update checks query GitHub Releases directly without `grid` CLI, open validated platform asset downloads when CLI is absent, standalone install/update + SSH prerequisites are documented in `docs/site/install.md`, and the app operates against a compatible older server while another window stays connected

### Behavioral Correctness

- [x] A-009 R2: Bound host views enforce main-process `webRequest.onBeforeRequest` origin confinement for subframes and subresources; offline views retain `frame-src 'none'`
- [x] A-010 R4: Pure-Grid popout route validation rejects protocol-relative `//`, backslashes, `..`, control characters, cross-origin URLs, and missing `?pop=` parameters

### Scenario Coverage

- [x] A-011 R1, R3, R5: Automated Electron E2E exercises cold start without local daemon/CLI, direct VM access, SSH tunnel access, and continued VM `gmuxd` activity after `Grid.app` exit
- [x] A-012 R2, R4, R6: Automated Electron E2E exercises code-server, guest tile isolation, GUI, previews/evaluation links, deep links, popouts, `401` login recovery, disconnected/removed host recovery, and workspace restoration on reconnect while other hosts/windows stay connected
- [x] A-013 R7, R8: Automated tests verify two-way concurrent `hosts.yaml` mutations with Go `grid hosts` CLI (no local daemon), CLI `default_host` isolation, standalone CLI-free update check, and compatibility against an older server

### Edge Cases & Error Handling

- [x] A-014 R3: SSH tunnel validation rejects unsafe targets/ports and surfaces actionable prerequisite diagnostics for missing `ssh`, untrusted host keys, failed key auth, and refused remote ports without bypassing `known_hosts`
- [x] A-015 R7: Stale `.wlock` directories left by a crashed writer recover cleanly without corrupting `hosts.yaml` or losing entries

### Code Quality

- [x] A-016 Pattern consistency: New modules (`ssh-tunnel.ts`, `deep-link.ts`) stay electron-free with colocated `node --test` suites matching `app/desktop/src/` conventions; Go changes pass `just lint` and `go test -race`
- [x] A-017 No unnecessary duplication: Shared URL resolution (`resolveHostHttpUrl`/`resolveHostWsUrl`/`hostStorageKey`) and existing `hosts-yaml.ts`/`hosts.ts` helpers are reused without parallel copies
- [x] A-018 Test intent comments and isolated fixtures: Every added/modified Playwright `test()` in `app/desktop/tests/e2e/` carries JSDoc `Proves:` and `Steps:` blocks, and all tests/demos run exclusively on throwaway isolated fixtures with zero impact on live workspaces

### Security

- [x] A-019 R3, R6, R7: Zero shell-string subprocess invocations (explicit argv slices only — Constitution I); zero credentials/tokens persisted to `hosts.yaml`, `hosts.json`, or `localStorage`; in-memory auth tokens never leak to other host origins or preload-free web-tile guest partitions

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/desktop/src/bundled-ui.ts:89` (`resolveBundledUiEnabled`) — replaced in `app/desktop/src/main.ts` by `resolveEffectiveBundledUi` and now referenced only by `app/desktop/src/bundled-ui.test.ts`

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Confident | Default `DEFAULT_BUNDLED_UI = true` when `dist/ui/index.html` is staged while degrading cleanly to viewer mode when unstaged and preserving `--no-bundled-ui` / `GRID_DESKTOP_BUNDLED_UI=0` / `prefs.ui.bundledUi: false` | Enables standalone packaged Grid.app against headless `gridd` by default without breaking unstaged dev checkouts or transition rollback | S:75 R:85 A:80 D:75 |
| 2 | Certain | Use atomic `<hostsPath>.wlock` directory locking with owner `{pid, ts}` stale recovery in both Go `internal/hosts` and Desktop `hosts-yaml.ts` alongside Go's existing `flock` on `.lock` | Zero native addons or macOS-absent `flock(1)` dependency while guaranteeing cross-process concurrency safety and older-Go compatibility | S:80 R:85 A:90 D:80 |
| 3 | Certain | Store SSH tunnel specs strictly in desktop-only `<userData>/hosts.json` and force `webProxyModeFor` to classify tunneled hosts as remote (`proxy`/`legacy`) | Preserves `hosts.yaml` v1 purity and ensures tunneled web-tile guests resolve `localhost` on the remote VM | S:85 R:80 A:85 D:80 |
| 4 | Confident | Keep HTTP `401` bearer auth tokens strictly in memory keyed by `hostId` and inject via `hostFetch` + bound-view `webRequest.onBeforeSendHeaders` | Satisfies zero-credential-in-registry invariant and isolates auth tokens from other hosts and guest partitions | S:75 R:80 A:80 D:70 |

4 assumptions (2 certain, 2 confident, 0 tentative).
