---
type: memory
description: "Local UI delivery, Electron IPC and request boundaries, shared hosts.yaml v2 registry, prefs.json viewer state, guest partitions, deep links and desktop recovery."
---
# Electron host isolation

**Domain**: grid/ui

## Boot and view identity

`app/desktop/src/main.ts` creates the shell and binds each managed view to its registered host. `scripts/stage-desktop-ui.sh` stages the built React bundle in `app/desktop/dist/ui/`. The packaged default comes from `DEFAULT_BUNDLED_UI` in `prefs.ts`. CLI switches take precedence over `GRID_DESKTOP_BUNDLED_UI` and the saved `ui.bundledUi` preference. `bundled-ui.ts` owns mode selection, asset path containment, and history fallback under `grid-app://ui/` (including `/tab_<12>`, `/workspace*`, and `/plan*`).

The trusted UI boots directly into the live `/workspace` shell with a single top bar (`TitlebarStrip`) even while 0 hosts are registered or every host is unavailable. `preload.ts` exposes `window.gridShell`. Privileged calls require a registered view and the trusted main frame. In bundled mode the shared local origin alone cannot distinguish hosts. The main process checks the view's binding and passes its host through the bridge. [HostConnection](/grid/ui/routes-and-shell.md) sends API requests and subscribes to streams directly.

On launch, `main.ts` evaluates `evaluateStartupAutoStart` (`local-daemon.ts`) asynchronously without blocking window render: when local supervised `gridd` is installed and stopped and `prefs.json`'s `localDaemon.autoStart` is `true` (default), it starts `gridd` in the background, streams structured lifecycle events to the renderer (`WelcomeTab` / `HostRecoveryTab`), and attaches the local workspace once healthy without disrupting an active remote host view (`decideLocalAttachAction`). Setting `localDaemon.autoStart: false` (under **Settings → Hosts → This computer**) or invoking an explicit user Stop (`markExplicitLocalDaemonStop`) suppresses auto-start for the remainder of the app session.

## Request and guest confinement

- The bundled document's CSP permits the frame schemes needed by editors and previews. Main-process `webRequest` filtering checks destinations against the individual view's host and canonical origin. Use host-resolved URLs for code-server, presented artifacts, files, proxies and GUI streams.
- The scoped WebSocket exception strips `Origin` and `Sec-Fetch-Site` only on bound connections to `/ws/state`, `/ws/grid/terminals`, `/ws/terminals` and GUI paths. `/ws/tunnel`, unrelated origins and guest partitions stay outside that exception. The server still validates browser origins.
- A web tile runs in a separate `WebContentsView` without the trusted preload. Its persistent session partition is `persist:rk-web:<host.id>`. The partition name is a storage key. Cookies stay separate from the shell and other hosts. `web-views.ts` manages guest visibility and lifetime as bounds, occlusion and owner windows change.
- A renderer authentication token lives in memory for its host. Neither `hosts.yaml` nor `prefs.json` holds bearer tokens.

## Connections and navigation

`hosts-yaml.ts` and `hosts.ts` share `~/.config/grid/hosts.yaml` (schema version 2: `hosts: [{ url, host_id? }]`, verified `default_host`, optional `cache` by `host_<12>`) with the Go registry. Cooperating writers serialize updates via a `.wlock` directory and atomic rename; unsupported versions (e.g. `version: 3`), corrupt files, and legacy v1 files with unresolved defaults are never silently overwritten. `main.ts` watches the parent directory of `hosts.yaml` (plus focus and startup reconciliation) to detect CLI and local `gridd` edits while open and on next launch.

Electron's duplicate `hosts.json` store and desktop SSH tunnel management (`ssh-tunnel.ts`, SSH subprocesses, SSH IPC/preload APIs, and SSH onboarding forms) are retired. Viewer choices (active host, sidebar order, per-host `lastPaths`), local loopback host discovery, and one-time retired SSH host notices live in `<userData>/prefs.json`. Verified state is keyed by durable `host_<12>` IDs; unverified offline entries use a deterministic `unverified:<url>` key until `/api/health` verification promotes them. Mismatched `host_id` responses stop connection (`id_conflict` / `host_id_mismatch`) until the user confirms `hosts:replace-identity`. Legacy SSH-only records in `hosts.json` never become localhost registrations and surface an **Add HTTPS address** path for former SSH users. `tunnel-proxy.ts` and `web-proxy.ts` remain for WebSocket-backed web tile guest routing, and `ssh_host` remains for editor deeplinks. Selecting a view is a window operation and leaves the CLI `default_host` intact. Quitting the app tears down desktop connections while remote servers and terminal engines continue running.

`deep-link.ts` (`resolveDeepLinkOutcome`) and `window-open.ts` (`parseCanonicalTabUrl`, `resolveHostTabDeeplink`) strictly validate canonical HTTPS Tab URLs (`https://<fqdn>[:port]/tab_<12>`) and `grid://open?url=<percent-encoded-canonical-HTTPS-URL>` payloads (requiring a single `url` query parameter with no fragment, path, credentials, IP literal, short hostname, `/_grid/` prefix, or arbitrary redirect target) alongside `grid://host/…` SPA routes (261231-zt4b-https-tab-links-handoff-cleanup). Origin lookup matches registered hosts via `findHostByIdentity` with zero active-host fallback:

- **Registered host match**: `main.ts` switches to the matching host's `WebContentsView` (preserving the outgoing host's Page/Pane layout and selection), navigates to `/tab_<12>`, and retains normal `401` token authentication, TLS checks, API v2 negotiation, and offline diagnostics.
- **Unregistered origin or invalid `grid://open` payload**: `main.ts` focuses the main window and emits `deeplink:error` IPC diagnostics (`onDeepLinkError` in `preload.ts`) naming the rejected origin/reason without falling back to the active host.
- **External `/tab_<12>` websites and unrelated routes**: Receive zero Grid shell privileges and open in the external browser when navigated or clicked.

`popout.ts` uses workspace URLs and popout search state. A guest may move between windows while retaining its web session. Local service actions in `local-daemon.ts` operate on supervised `gridd` even before registration.

## Host linking workflows and local tailnet IPC

`preload.ts` and `main.ts` expose additive `tailscale:local-status`, `tailscale:local-enable`, and `tailscale:local-retry` IPC handlers (strictly talking to verified loopback `gridd` with `X-Grid-Api-Version: 2`) plus `failureClass` classification (from `tailnet-transport.ts`) on `hosts:check` failures.

- **Settings → Hosts** (`settings-remote-panel.tsx`, `settings-remote-this-host.tsx`, `settings-remote-other-hosts.tsx`, rendered inside the ephemeral `SettingsTab`) renders **This computer** above **Other hosts** even while viewing a remote host or completely offline, displaying local `gridd` setup/status, the **Auto-start local server on app launch** toggle (`localDaemon.autoStart`), Tailscale sign-in/approval/Tailnet Lock/certificate/error steps, distinct **Can reach other hosts** (`canReachHosts`) vs **This computer can receive links** (`canReceiveLinks`) diagnostics, and **Copy address**.
- **Link new host** (`SETTINGS_PLACES.linkHost`) displays the single `https://grid.hexokit.com/link` command from this computer's verified canonical source, detects automatic registrations to offer **Open Workspace** with separate viewer reachability checks, and exposes in-place setup gating and manual `grid hosts add <url>` fallback when callbacks are unavailable or partial.
- **Add existing host** (`SETTINGS_PLACES.addHost`) accepts HTTPS origins or bare `*.ts.net` names, previews reported name/color, saves offline without reciprocal registration, prompts **Set up Grid Tailscale** when outbound tailnet connectivity is missing, and handles repeat adds without duplicates. Both workflows are surfaced in `GridV2Sidebar`, `WelcomeTab` (State B), `HostMenu`, and the command palette (`Host: Link new host`, `Host: Add existing host`). **Open link in Grid** lives in `Cmd+K` and the desktop **Hosts → Open Link in Grid…** menu (`menu.ts`, `open-link-dialog.tsx`), never as a Welcome hero CTA.
- **Outage diagnostics**: `classifyLocalOutage` (`lib/host-workflows.ts`) consolidates local `gridd`/Tailscale/transport outages into one local banner while leaving isolated remote VM failures scoped to that host row and its non-blocking in-stage `HostRecoveryTab`. Renaming and recoloring always go through the owning host's Settings API.

## Verification

Use the Electron-free tests for `bundled-ui`, `deep-link`, `window-open`, `hosts-yaml`, `hosts`, `local-daemon`, `prefs`, and `grid-v2-bridge` to exercise path traversal, origin matching, strict `grid://open` revalidation, v2 registry parsing/locking, legacy SSH retirement, ID conflict handling, local deduplication, cache refresh/clear, startup auto-start policy, and API v2 host-scoped Page/Tab IPC isolation. `just test-desktop-e2e local-daemon-autostart`, `offline-settings-tab`, `registry-v2-cutover`, `bundled-ui-two-hosts`, `bundled-recovery-and-sync`, `bundled-navigation-resources`, and `tab-link-handoff` cover non-blocking local `gridd` auto-start, zero-host offline Welcome/Settings/`hosts.yaml` editing, live `hosts.yaml` watch sync, ID conflict recovery, retired SSH migration notice, two independently bound servers, cross-host `grid://open` handoff with `401` auth retention, and visible unregistered-origin errors. Test switch, reconnect and credential failure with overlapping workspace names so wrong-host routing is observable.

## Grid Pages API v2 desktop bridge

`app/desktop/src/grid-v2-bridge.ts` (and renderer wrapper `app/frontend/src/lib/shell-grid-v2.ts`) holds the Electron-free API v2 desktop bridge with `DESKTOP_GRID_V2_ACTIVATION_POINT` as the cutover seam for `api-version.ts`, `preload.ts`, and `main.ts`:

- `negotiateDesktopHostV2` enforces `X-Grid-Api-Version: 2`, durable `host_<12>` identity, and strict HTTPS FQDN canonical origin parsing (null/ID-only fallback when absent).
- `DesktopHostV2Registry` tracks `(windowId, hostId)` Page/Tab selection (`selectedPageId`, `focusedTabId`, `visibleTabIds`, waiting/active-work counts), preserving each host's selection across host switches and deduping waiting counts across duplicate windows.
- `parseV2HostStateReport`, `parseV2TabAddressPayload`, `parseV2WebGuestPayload`, and `validateV2MoveBridgeRequest` enforce sender host binding, reject `pane_<ULID>` and retired `ws_`/`stk_`/`sfc_`/`res_` prefixes, scope native web guests to `(hostId, tab_<12>)`, and fail closed on cross-host moves (`422 cross_host_move_forbidden`).

## Design Decisions

### Structured Discriminated Deep-Link Resolution in Electron
**Decision**: Return a discriminated `DeepLinkOutcome` (`ok` vs `invalid_url` / `unregistered_origin` / `unrelated_route`) from `app/desktop/src/deep-link.ts` and forward `deeplink:error` IPC notifications (`preload.ts`) to the renderer when a `grid://open` handoff fails revalidation or targets an unregistered origin, while leaving unrelated routes and external `/tab_<12>` sites alone.
**Why**: Silently returning `false` leaves users without feedback when a host is unregistered or a payload is invalid, whereas falling back to the active host leaks traffic across hosts.
**Rejected**: Boolean `resolveDeepLink` return (cannot distinguish external links to open in the system browser from rejected `grid://open` errors) or silently falling back to the active host.
*Introduced by*: 261231-zt4b-https-tab-links-handoff-cleanup
