---
type: memory
description: "Local UI delivery, Electron IPC and request boundaries, direct and SSH hosts, guest partitions, deep links and desktop recovery."
---
# Electron host isolation

**Domain**: grid/ui

## Boot and view identity

`app/desktop/src/main.ts` creates the shell and binds each managed view to its registered host. `scripts/stage-desktop-ui.sh` stages the built React bundle in `app/desktop/dist/ui/`. The packaged default comes from `DEFAULT_BUNDLED_UI` in `prefs.ts`. CLI switches take precedence over `GRID_DESKTOP_BUNDLED_UI` and the saved `ui.bundledUi` preference. `bundled-ui.ts` owns mode selection, asset path containment and history fallback under `grid-app://ui/`.

The trusted UI can start while every host is unavailable. `preload.ts` exposes `window.gridShell`. Privileged calls require a registered view and the trusted main frame. In bundled mode the shared local origin alone cannot distinguish hosts. The main process checks the view's binding and passes its host through the bridge. [HostConnection](/grid/ui/routes-and-shell.md) sends API requests and subscribes to streams directly.

## Request and guest confinement

- The bundled document's CSP permits the frame schemes needed by editors and previews. Main-process `webRequest` filtering checks destinations against the individual view's host and canonical origin. Use host-resolved URLs for code-server, presented artifacts, files, proxies and GUI streams.
- The scoped WebSocket exception strips `Origin` and `Sec-Fetch-Site` only on bound connections to `/ws/state`, `/ws/grid/terminals`, `/ws/terminals` and GUI paths. `/ws/tunnel`, unrelated origins and guest partitions stay outside that exception. The server still validates browser origins.
- A web tile runs in a separate `WebContentsView` without the trusted preload. Its persistent session partition is `persist:rk-web:<host.id>`. The partition name is a storage key. Cookies stay separate from the shell and other hosts. `web-views.ts` manages guest visibility and lifetime as bounds, occlusion and owner windows change.
- A renderer authentication token lives in memory for its host. Neither the direct registry nor SSH definitions hold bearer tokens.

## Connections and navigation

`hosts-yaml.ts` shares direct origins and the CLI default with the Go registry. Cooperating writers serialize updates via a `.wlock` directory. Selecting a view is a window operation and leaves that default intact.

`ssh-tunnel.ts` owns the desktop-only OpenSSH process. Definitions in `hosts.json` include the target, remote service port and optional SSH port and identity file. The launcher uses an argument vector and batch mode. Inspect tunnel status and local origin before diagnosing HTTP errors. `tunnel-proxy.ts` handles guest traffic for a remote host. Quitting the app tears down desktop connections while the remote server and terminal engines continue running.

`deep-link.ts` resolves HTTP(S) links by registered host identity and `grid://host/…` links by registered ID or name. Route parsing is separate from host selection. `popout.ts` uses workspace URLs and popout search state. A guest may move between windows while retaining its web session. Local service actions in `local-daemon.ts` operate on supervised `gridd` even before registration.

## Verification

Use the Electron-free tests for `bundled-ui`, `deep-link`, `hosts-yaml`, `ssh-tunnel`, and `grid-v2-bridge` to exercise path traversal, origin matching, host persistence, launch arguments, and API v2 host-scoped Page/Tab IPC isolation. `just demo bundled-ui-two-hosts` covers offline start and two independently bound servers. Test switch, reconnect and credential failure with overlapping workspace names so wrong-host routing is observable.

## Grid Pages API v2 desktop bridge

`app/desktop/src/grid-v2-bridge.ts` (and renderer wrapper `app/frontend/src/lib/shell-grid-v2.ts`) holds the Electron-free API v2 desktop bridge with `DESKTOP_GRID_V2_ACTIVATION_POINT` as the cutover seam for `api-version.ts`, `preload.ts`, and `main.ts`:

- `negotiateDesktopHostV2` enforces `X-Grid-Api-Version: 2`, durable `host_<12>` identity, and strict HTTPS FQDN canonical origin parsing (null/ID-only fallback when absent).
- `DesktopHostV2Registry` tracks `(windowId, hostId)` Page/Tab selection (`selectedPageId`, `focusedTabId`, `visibleTabIds`, waiting/active-work counts), preserving each host's selection across host switches and deduping waiting counts across duplicate windows.
- `parseV2HostStateReport`, `parseV2TabAddressPayload`, `parseV2WebGuestPayload`, and `validateV2MoveBridgeRequest` enforce sender host binding, reject `pane_<ULID>` and retired `ws_`/`stk_`/`sfc_`/`res_` prefixes, scope native web guests to `(hostId, tab_<12>)`, and fail closed on cross-host moves (`422 cross_host_move_forbidden`).
