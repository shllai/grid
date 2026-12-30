# Intake: Complete Desktop Navigation, Resources and Recovery (SHL-175)

**Change**: 261230-6nde-desktop-navigation-resources-recovery
**Created**: 2026-12-30

## Origin

Initiated one-shot from Linear plan issue **SHL-175** (`F · Complete desktop navigation, resources and recovery`) under plan **Grid Client–Server Architecture** (`70174c527c42`), building directly on shipped upstream results **SHL-172** (PR #11 — opt-in OS supervision for headless `gridd` and independent `gmuxd` engines) and **SHL-173** (PR #13 — packaged Electron React UI on `grid-app://ui/` connected to two hosts).

> Issue Brief: SHL-175 — F · Complete desktop navigation, resources and recovery
>
> Outcome and acceptance checks:
> Route code-server, guest tiles, GUI, previews, evaluation links and SSH tunnels. Preserve host selection, preferences, deep links, history and popouts. Exercise local server controls and a Mac without local `gridd`. Verify offline recovery, guest isolation and continued VM activity after app exit.
>
> Implementation notes:
> Exercise a cold start without a local daemon, direct VM access, login recovery, a tunnel and a disconnected host. Verify remaining hosts still work and reconnect restores the selected workspace without leaking credentials, input or history. Local service controls must work while the local API is down.
>
> Standalone desktop and shared hosts:
> - On a clean Mac with only the desktop app installed, add and operate a remote VM directly and through a supported SSH tunnel. The app owns connectivity without invoking a locally installed grid CLI or gridd. State any SSH prerequisites. Keep local server controls optional and handle a missing installation gracefully.
> - Reuse `~/.config/grid/hosts.yaml` and `GRID_CONFIG_DIR` with the Go client. Preserve existing entries, canonical URLs and desktop-only history, colors and window selection. Test two-way add, edit, rename and removal with no local daemon. Preserve concurrent changes and keep credentials out of the shared registry.
> - Browsing a different host cannot retarget CLI commands. Test a removed or offline host, recovery, and an independent app update against a compatible older server. Keep other windows connected. Provide a standalone desktop installation and update path usable without the CLI.

## Why

SHL-173 proved that a packaged Electron React UI (`grid-app://ui/`) can boot offline and operate terminals and state across two headless `gridd` hosts, but left several desktop-critical surfaces unfinished or opt-in:

1. **Host-served resource routing is incomplete under `grid-app://ui/`**:
   - `CodeSurface` (`app/frontend/src/components/code-surface.tsx`) and `GridVSCodeSurface` (`app/frontend/src/components/grid/surfaces/grid-vscode-surface.tsx`) mount `<iframe src="/code/?...">`, which hits `grid-app://ui/code/` (404-blocked by `bundled-ui.ts`) and is further blocked by `bundledUiCspHeader()` setting `frame-src 'none'`.
   - `ArtifactPreviewModal` (`app/frontend/src/components/plan/artifact-preview-modal.tsx`) mounts `<iframe src={artifact.previewUrl}>` and `<a href={src}>` with root-relative `/present/...`, `/files/...`, `/proxy/...`, and `/api/plans/{id}/artifacts/...` paths, which likewise break under `grid-app://ui/`.
   - Several secondary SPA sites still read `window.location.origin` or `window.location.href` directly (`settings-linear-auth.tsx` OAuth `postMessage` origin check, `grid-webview-surface.tsx` `handleOpenExternal`, `top-bar.tsx` reload fetch, `grid-surface-state-overlay.tsx`, `settings-remote-panel.tsx`, `settings-dialog.tsx`, `grid-workspace-page.tsx`).
2. **Popouts, host-scoped state, and deep links have gaps in pure-Grid bundled mode**:
   - `app/desktop/src/popout.ts` `parsePopoutPayload` still enforces legacy 2-segment `/<server>/<window>` pathnames (`segments.length !== 3`), rejecting pure-Grid `/workspace/<ws>/<tab>?pop=...` routes.
   - `app/frontend/src/instance-accent.ts` and per-host `localStorage` stores (`compose-draft-store.ts`, `palette/mru.ts`, `session-context.tsx` selected server/workspace) do not all namespace via `hostStorageKey(...)` in bundled mode, risking cross-host leakage of accent colors, compose drafts/sent history, or UI history.
3. **Standalone clean-Mac connectivity lacks app-owned SSH tunnels and CLI-free updates**:
   - Prior SSH tunnel code was retired in HexoKit (`#1390`); today a user on a clean Mac with only `Grid.app` installed (no local `grid` CLI or `gridd`) cannot reach a remote VM over an SSH tunnel without manually managing port forwards outside the app.
   - `app/desktop/src/update-check.ts` and `main.ts` rely exclusively on spawning `grid desktop status` and `grid desktop update`, which silently fails on a clean Mac without the CLI installed.
4. **Local server controls and recovery do not cover supervised `gridd`, missing installs, or auth/login recovery**:
   - `app/desktop/src/local-daemon.ts` and `main.ts` drive only legacy `grid daemon start|stop|restart|status` and do not integrate with SHL-172's opt-in OS-supervised `gridd` (`grid daemon supervise status|start|stop|restart|diagnose --json`) or gracefully present optional/absent local controls on a clean Mac.
   - Bundled-UI `HostConnection` / `BundledHostStatus` tracks `offline`, `connecting`, `connected`, `cert_error`, `version_incompatible`, and `disconnected`, but lacks an explicit `auth_required` / login recovery path for `401 Unauthorized` (`GRID_API_TOKEN`) or tunnel auth failures, and lacks edit-URL/tunnel-edit/remove/local-control actions directly from the bundled recovery view.
5. **Concurrent `hosts.yaml` mutations between Go CLI and Desktop Shell are unlocked on the Desktop side**:
   - Go `internal/hosts.Update` serializes mutations via `fsatomic.AcquireLock(path + ".lock")`, while `app/desktop/src/hosts-yaml.ts` `mutateHostsYaml` performs bare load → atomic-rename without cross-process locking, risking lost updates under concurrent CLI + Desktop edits.

Completing SHL-175 makes the packaged `Grid.app` a genuinely standalone multi-host desktop client that operates headless `gridd` VMs directly or over SSH tunnels, shares `~/.config/grid/hosts.yaml` safely with the Go CLI, recovers cleanly from every offline/auth/disconnect failure, and keeps remote VM sessions alive after app exit.

## What Changes

### 1. Packaged UI Default Activation & Resource Routing (Code-Server, Guest Tiles, GUI, Previews, Evaluation Links)

- **Default packaged UI activation (`app/desktop/src/prefs.ts`, `app/desktop/src/bundled-ui.ts`, `app/desktop/src/main.ts`)**:
  - Flip `DEFAULT_BUNDLED_UI` to `true` when staged `dist/ui/index.html` is present (preserving `--bundled-ui` / `--no-bundled-ui` CLI flags, `GRID_DESKTOP_BUNDLED_UI=0|1`, and `prefs.ui.bundledUi` override precedence; when `dist/ui/index.html` is absent and `--bundled-ui` was not explicitly forced, fall back cleanly to viewer mode so existing dev/legacy flows stay unbroken).
- **Scoped CSP & outbound confinement (`app/desktop/src/bundled-ui.ts`, `app/desktop/src/main.ts`)**:
  - Update `bundledUiCspHeader(opts?: { allowHostFrames?: boolean })`:
    - Offline views (`OFFLINE_HOST_ID`): keep `frame-src 'none'`.
    - Bound host views: set `frame-src http: https:` (or exact bound origin + canonical origin when served per-view / confined via `webRequest.onBeforeRequest`) while keeping `script-src 'self'`, `object-src 'none'`, `base-uri 'self'`.
    - Main-process `session.defaultSession.webRequest.onBeforeRequest` enforces strict per-view origin confinement for ALL subresources and subframes (`subFrame`, `xhr`, `webSocket`, `image`, etc.) targeting only the sender view's bound `host.url` or `host.canonicalUrl` (blocking cross-host or arbitrary external iframe embeds).
  - Verify `shouldStripBundledWsHeaders` continues to strip `Origin`/`Sec-Fetch-Site` strictly for bound views on `/ws/state`, `/ws/grid/terminals`, `/ws/terminals`, and `/ws/gui/*` (never `/ws/tunnel`).
- **Code-server surface (`app/frontend/src/components/code-surface.tsx`, `app/frontend/src/components/grid/surfaces/grid-vscode-surface.tsx`)**:
  - Resolve `/code/?workspace=...` and `/code/?folder=...` through `resolveHostHttpUrl(...)` in bundled mode so the iframe loads from `<boundOrigin>/code/?...` instead of `grid-app://ui/code/`.
  - Keep same-origin `contentDocument` chord-reclaim and `onFolderNavigated` access safely guarded by `try/catch` (cross-origin `grid-app://ui` → `http(s)://host` degrades cleanly without throwing, while host-side `/code/` proxy + `code-server` session state remain keyed on `<hostOrigin>/code/`).
- **Previews & evaluation links (`app/frontend/src/components/plan/artifact-preview-modal.tsx`, `app/frontend/src/lib/plan-artifacts.ts`, `app/frontend/src/lib/terminal-links.ts`, `app/frontend/src/components/grid/surfaces/grid-webview-surface.tsx`)**:
  - In `ArtifactPreviewModal`, resolve `artifact.sameOrigin` preview/evaluation paths (`/present/...`, `/files/...`, `/proxy/...`, `/api/plans/{id}/artifacts/...`) via `resolveHostHttpUrl(url)` for both `<iframe src>` and `<a href target="_blank">` ("Open in new tab ↗").
  - In `GridWebviewSurface`, resolve relative `rawAddress` (`/proxy/...`, `/present/...`, `/files/...`, `/api/plans/.../artifacts/...`) via `resolveHostHttpUrl` inside `handleOpenExternal` before `window.open`, and verify native guest (`web-frame-native.tsx`) + iframe fallback (`web-frame-iframe.tsx`) route all host-relative previews, evaluation links, and dev-server `/proxy/{port}` addresses to the bound host origin.
  - Ensure terminal clickable links and evaluation links (`terminal-links.ts`, `web-url.ts`) resolve host-relative preview/artifact URLs against the bound host origin in bundled mode.
- **GUI surface (`app/frontend/src/components/gui-surface.tsx`, `app/frontend/src/components/grid/surfaces/grid-gui-surface.tsx`)**:
  - Verify `/ws/gui/host` WS connection via `resolveHostWsUrl`, `/api/gui/*` HTTP calls (`ping`, `resize`, `restart`) via `hostFetch`, and bound-view WS header stripping against headless `gridd`.
- **Remaining `window.location` audit in bundled mode**:
  - `app/frontend/src/components/settings-linear-auth.tsx`: accept `event.origin` matching bound host `conn.origin` (or `conn.canonicalUrl`) in bundled mode for OAuth callback `postMessage`.
  - `app/frontend/src/components/top-bar.tsx`: skip `fetch(window.location.href)` when on `grid-app://ui/` (probe bound host `/api/health` or reload state socket instead).
  - `app/frontend/src/components/grid/surfaces/grid-surface-state-overlay.tsx`, `settings-remote-panel.tsx`, `settings-dialog.tsx`, `grid-workspace-page.tsx`: resolve base origin/hostname from `getActiveHostConnection()` in bundled mode instead of `window.location.origin` / `window.location.hostname`.

### 2. Standalone App-Owned SSH Tunnels (Zero Local CLI or `gridd` Required)

- **New electron-free tunnel manager module (`app/desktop/src/ssh-tunnel.ts` + `ssh-tunnel.test.ts`)**:
  - Manages per-host local TCP port-forwarding tunnels using the system OpenSSH client (`ssh`) spawned via `child_process.spawn` with explicit argument slices — NEVER shell strings (Constitution I):
    ```ts
    const args = [
      "-N",
      "-T",
      "-o", "BatchMode=yes",
      "-o", "ExitOnForwardFailure=yes",
      "-o", "ServerAliveInterval=15",
      "-o", "ServerAliveCountMax=3",
      "-o", "ConnectTimeout=10",
      ...(cfg.sshPort ? ["-p", String(cfg.sshPort)] : []),
      ...(cfg.identityFile ? ["-i", cfg.identityFile] : []),
      "-L", `127.0.0.1:${localPort}:127.0.0.1:${remotePort}`,
      "--",
      cfg.target,
    ];
    ```
  - Strict input validation (`validateSshTunnelConfig`):
    - `target`: non-empty, trimmed, max 255 chars, no leading `-`, no whitespace, no control characters, no shell metacharacters (`[;&|`$()<>\\'"\n\r]`), supporting `[user@]host` and `~/.ssh/config` host aliases.
    - `remotePort`: integer `1..65535` (default `6133`).
    - `sshPort`: optional integer `1..65535`.
    - `identityFile`: optional path with no control chars / NUL / leading `-` (never storing private key contents or passphrases).
    - **No passwords, passphrases, or tokens** are ever accepted or persisted; authentication relies exclusively on system OpenSSH (`~/.ssh/config`, `ssh-agent`, key-based auth) and `known_hosts` verification (never `StrictHostKeyChecking=no`).
  - **SSH prerequisite & error classification (`classifySshTunnelError`)**:
    - `ssh_missing`: `ENOENT` on `ssh` binary → actionable message naming OpenSSH prerequisite.
    - `host_key_failed`: `Host key verification failed` → actionable message instructing `ssh <target>` once in Terminal to trust the host key.
    - `auth_failed`: `Permission denied` / `BatchMode` → actionable message stating key-based / `ssh-agent` / `~/.ssh/config` prerequisite.
    - `forward_failed` / `connection_refused`: remote `gridd` not listening on `remotePort` or SSH unreachable.
  - **Lifecycle & clean exit**:
    - Allocates an ephemeral loopback port on `127.0.0.1` (`net.createServer().listen(0, "127.0.0.1")`) per tunneled host at connect time.
    - Tracks live state per host (`idle` | `starting` | `connected` | `disconnected` | `error`, `localOrigin`, `lastError`, `errorCode`).
    - On tunnel startup, waits until TCP port accepts connections and `GET http://127.0.0.1:<localPort>/api/health` succeeds (with API compatibility check).
    - Supports explicit reconnect (`hosts:reconnect-tunnel` / Retry) without blocking other hosts or windows.
    - Tears down active `ssh` child processes (`SIGTERM` → bounded `SIGKILL` grace) on host removal, URL/tunnel edit, and `app.on("before-quit")` / `will-quit` — **never touching remote VM `gridd` or `gmuxd` processes**, which continue running after app exit.
- **Desktop-only storage (`app/desktop/src/hosts.ts`)**:
  - Add optional additive `sshTunnel?: SshTunnelConfig` (`{ target: string; remotePort: number; sshPort?: number; identityFile?: string }`) on `HostEntry` in `<userData>/hosts.json` (schema v1).
  - Update `isDirectRemoteEntry(entry)` so SSH-tunneled entries are **desktop-only** and NEVER exported to `~/.config/grid/hosts.yaml` (keeping `hosts.yaml` strictly direct HTTP(S) origins with zero credentials or ephemeral loopback ports).
  - Retire the old filter that dropped entries carrying legacy `remote` without touching valid `sshTunnel` entries; keep rejecting legacy `remote` string entries cleanly.
- **Guest tile proxy routing for tunneled hosts (`app/desktop/src/web-proxy.ts`, `app/desktop/src/main.ts`)**:
  - Update `webProxyModeFor(host, localOrigin, probeOk, platform)` so an entry with `sshTunnel` set is ALWAYS classified as **remote** (never `direct`), forcing `/ws/tunnel` proxy mode when supported so web-tile guests opening `localhost:<devPort>` resolve on the remote VM rather than the user's Mac.
- **UI for adding & editing SSH-tunneled hosts (`app/desktop/src/welcome/`, `app/frontend/src/components/desktop-shell/bundled-host-status.tsx`, `app/frontend/src/components/settings-remote-panel.tsx`, `app/desktop/src/preload.ts`)**:
  - Expose direct URL vs SSH tunnel mode when adding/editing a host in the desktop app (target, remote port default `6133`, optional SSH port), displaying concise SSH prerequisites inline (`OpenSSH client, key-based / ssh-agent auth, trusted known_hosts`).
  - Pass `sshTunnel` / tunnel status via `window.gridShell.hosts` IPC (`hosts:add-ssh`, `hosts:update-ssh`, `hosts:reconnect-tunnel`, `hosts:test-ssh`).

### 3. Host Selection, Preferences, Deep Links, Navigation History & Popouts

- **Per-host `localStorage` isolation (`app/frontend/src/instance-accent.ts`, `app/frontend/src/lib/compose-draft-store.ts`, `app/frontend/src/lib/palette/mru.ts`, `app/frontend/src/contexts/session-context.tsx`)**:
  - Scope `INSTANCE_COLOR_STORAGE_KEY` in `instance-accent.ts` through `hostStorageKey(INSTANCE_COLOR_STORAGE_KEY)` (closing SHL-173's deferred caveat) so two hosts in bundled mode never overwrite each other's color echo cache.
  - Scope `COMPOSE_DRAFTS_STORAGE_KEY` and `COMPOSE_SENT_HISTORY_STORAGE_KEY` in `compose-draft-store.ts`, `PALETTE_MRU_KEY` in `palette/mru.ts`, and per-host selected server/workspace caches in `session-context.tsx` through `hostStorageKey(...)` so drafts, typed input, sent history, and selection never leak across hosts or survive into a different host's view.
  - Keep app-wide viewer preferences (`<userData>/prefs.json`: theme, zoom, appearance, bundled UI toggle, notifications) shared across hosts via `prefs:get`/`prefs:set`.
- **Deep links (`app/desktop/src/main.ts`, `app/desktop/electron-builder.yml`, `app/frontend/src/lib/shell-notifications.ts`, `app/frontend/src/lib/tab-ref.ts`, `app/frontend/src/components/desktop-shell/shell-hosts-context.tsx`)**:
  - Support `grid://` URL scheme registration (`app.setAsDefaultProtocolClient("grid")`, `open-url` on macOS, `second-instance` argv parsing on Linux/Windows) alongside canonical HTTPS tab/workspace deep links (`<hostOrigin>/workspace/<ws>/<tab>`, `?settings=<tab>`) and OS notification clicks.
  - Pure electron-free deep-link resolver (`app/desktop/src/deep-link.ts` + `deep-link.test.ts`) parsing `grid://host/<hostNameOrId>/workspace/<ws>[/<tab>]`, `grid://open?url=<canonicalTabUrl>`, and canonical HTTPS URLs matched via `findHostByIdentity(hosts, origin)` — switching/focusing the matching host view and navigating strictly to a validated single-slash SPA route remainder (rejecting `//`, `..`, control chars, unknown schemes, or unverified origins).
- **Navigation history & host selection (`app/desktop/src/main.ts`, `app/desktop/src/window-registry.ts`, `app/frontend/src/components/top-bar.tsx`)**:
  - Preserve per-window host selection (`windows.json`), per-host `lastPath` (captured on `did-navigate` and `did-navigate-in-page` for `grid-app://ui/...` routes), and per-view browser navigation history (`canGoBack`/`canGoForward`, top-bar `◀`/`▶`) across warm switches, host disconnects/reconnects, and app restarts.
  - On reconnect of a disconnected host view, restore the view's live route (or saved `lastPath`) and resync workspace/terminal state without clearing or leaking another host's history.
- **Popouts (`app/desktop/src/popout.ts`, `app/desktop/src/main.ts`, `app/frontend/src/lib/popout.ts` / workspace popout callers)**:
  - Update `parsePopoutPayload` in `app/desktop/src/popout.ts` to validate pure-Grid workspace popout routes (`/workspace/<ws>/<tab>?pop=...` — 3 non-empty segments — and `/workspace/<ws>?pop=...` — 2 non-empty segments) alongside retained `/<server>/<window>?pop=...`, still strictly requiring single leading `/`, no `\\`, no control chars, no `..`, same origin, and non-empty `?pop=` param.
  - In `shell:popout`, open the popout window with `attachHostView(win, viewHost, parsed.route)` (which loads `bundledUiRouteUrl(parsed.route)` in bundled mode), verify dedupe on `(openerWindowId, hostId, route)`, verify `stripPopParam` on New Window, and verify cross-window native web-tile guest move (`moveWebViewToWindow` / `parkWindowWebViewsInto`) works cleanly in bundled mode.

### 4. Local Server Controls (Working While Local API Is Down) & Clean Mac Graceful Absence

- **Supervised `gridd` + legacy daemon support (`app/desktop/src/local-daemon.ts`, `app/desktop/src/main.ts`, `app/desktop/src/recover.ts`, `app/desktop/src/menu.ts`)**:
  - Extend `local-daemon.ts` to detect and control BOTH:
    1. Opt-in OS-supervised `gridd` (`grid daemon supervise status --json`, `start`, `stop`, `restart`, `diagnose --json` from SHL-172) — preferred whenever `supervise status --json` reports `registered: true` (works completely offline even when local `gridd` HTTP API is down or crash-looping, distinguishing `server_down_engines_alive` vs `both_down` vs `healthy`).
    2. Legacy `grid daemon` (`grid daemon status --json`, `start`, `stop`, `restart`) as transition fallback when supervised `gridd` is not registered.
  - Add pure parsers (`parseSuperviseStatus`, `parseSuperviseDiagnose`) and extend `DaemonStatus` with optional `mode?: "supervised" | "legacy"` and `classification?: string` (e.g. `server_down_engines_alive`, showing users that live `gmuxd` terminals are still alive while the local server is down).
  - Never depend on local `GET /api/*` to inspect, start, stop, or restart a downed local server — all local service controls go through local CLI / OS service manager invocation with explicit argv arrays and bounded timeouts (Constitution I).
- **Clean Mac / missing local install handling**:
  - When neither `grid` nor `gridd` is installed locally (`installed: false`):
    - Cold start NEVER blocks, errors, or forces local daemon setup.
    - The Local Server menu section hides lifecycle actions cleanly (or renders a single non-intrusive disabled status `Local server: not installed (optional)` — zero error dialogs).
    - Remote host add/connect/switch/SSH-tunnel/recovery operations NEVER invoke `grid` or `gridd`.
    - `BundledHostStatus` shows local server controls ONLY when the disconnected host is a local loopback host AND a local installation is present (or shows a concise optional install note without blocking remote host usage).

### 5. Offline Recovery, Login Recovery, Disconnected Host Isolation & Reconnect

- **Auth / login recovery (`app/frontend/src/lib/host-connection.ts`, `app/frontend/src/components/desktop-shell/bundled-host-status.tsx`, `app/desktop/src/main.ts`, `app/desktop/src/preload.ts`)**:
  - Add `"auth_required"` to `HostConnectionStatus` in `host-connection.ts`.
  - When `hostFetch` or `connectToBoundHost` receives HTTP `401 Unauthorized` (e.g. `gridd` running with `GRID_API_TOKEN`) or an auth-gated response, transition that host's `HostConnection` to `status: "auth_required"` without affecting any other host or window.
  - Provide an in-memory, host-scoped bearer token store (`setHostAuthToken(hostId, token)` / `clearHostAuthToken(hostId)`) kept **strictly in memory** (NEVER written to `hosts.yaml`, `hosts.json`, `localStorage`, or logs, and NEVER sent to any other host origin or any web-tile guest partition).
  - In `hostFetch` and main-process `webRequest.onBeforeSendHeaders` (for that bound view's HTTP/WS upgrades to that host's origin), attach `Authorization: Bearer <token>` when set for that `hostId`, and clear/re-prompt on `401`.
  - In `BundledHostStatus`, render a clean Login / Token Recovery form when `status === "auth_required"` (password-masked token input + Connect/Retry + Switch Host), and clear the form input immediately after submit so credentials never linger in DOM/draft state.
- **Complete bundled recovery surface (`app/frontend/src/components/desktop-shell/bundled-host-status.tsx`, `app/desktop/src/main.ts`)**:
  - Support every failure mode in bundled mode:
    - `offline`: cold start with zero hosts or unattached offline view — add direct URL or SSH tunnel host, or connect to saved hosts.
    - `disconnected`: host unreachable or SSH tunnel dropped — Retry / Reconnect tunnel, Edit URL or SSH tunnel settings inline, Switch to any other saved host, Local server Start/Restart (only if local & installed), and confirmed Remove host.
    - `auth_required`: login / bearer token recovery.
    - `cert_error`: fail-closed TLS certificate diagnostic (zero bypass).
    - `version_incompatible`: fail-closed API/schema mismatch diagnostic (HTTP 426).
  - **Host & window isolation**: disconnecting, failing auth, removing, or restarting one host MUST NOT interrupt live connections, typing, terminals, or web-tile guests on any other host or window.
  - **Reconnect workspace restoration**: when a disconnected/auth-failed host recovers and transitions back to `connected`, the view keeps/restores its selected workspace/tab route (`lastPath`) and reconnects `/ws/state` + `/ws/grid/terminals` cleanly without leaking input or history.

### 6. Shared `hosts.yaml` Concurrent Sync & CLI Isolation

- **Cross-process lock in `app/desktop/src/hosts-yaml.ts` & `app/backend/internal/hosts/store.go`**:
  - Coordinate concurrent writes between Go (`grid hosts ...`) and Electron Desktop Shell (`mutateHostsYaml`) with zero native Node addons and zero external subprocesses:
    - Add an atomic lock-directory protocol (`<hostsPath>.wlock` via `mkdir` / `mkdirSync` with owner metadata `{pid, ts}` inside for stale-lock reaping after a bounded TTL, 5s wait / 25ms poll) used by Desktop's `mutateHostsYaml` AND acquired inside Go's `internal/hosts.Update` (alongside the existing `fsatomic.AcquireLock(path+".lock")` for full backward compatibility with older Go binaries).
  - Guarantee two-way add, edit (`setHostUrl` / `UpdateURL`), rename (`setHostName` / `UpdateName`), and remove (`removeHost` / `Remove`) with NO local daemon running, preserving:
    - `default_host` in `hosts.yaml` (updated on rename, cleared on removal of the default host, NEVER modified by desktop window/host switching)
    - existing `hosts.yaml` entries and `canonical_url` values
    - desktop-only `hosts.json` metadata (`id`, `lastPath`, `accentColor`, `nameOverride`, `sshTunnel`) and `windows.json` window selections
    - strict rejection of forbidden credential keys and URL userinfo on both sides.
- **Automated concurrent & two-way tests**:
  - Cross-process test running real `grid hosts add|remove|default|list` alongside Desktop's `hosts-yaml.ts` / `hosts.ts` mutators under `GRID_CONFIG_DIR` with no running daemon, verifying zero lost updates, preserved `default_host`, and CLI targeting isolation while browsing different hosts in Desktop.

### 7. Standalone Desktop Installation, CLI-Free Updates & Older-Server Compatibility

- **Standalone update check & update flow (`app/desktop/src/update-check.ts`, `app/desktop/src/main.ts`, `app/desktop/src/menu.ts`)**:
  - Add pure GitHub Release API parser and semver comparator (`parseLatestGithubRelease`, `isNewerSemver`, `selectDesktopReleaseAsset(assets, platform, arch)`) in `app/desktop/src/update-check.ts` matching `grid-desktop-<version>-<arch>.{dmg,AppImage,exe}`.
  - Update `refreshUpdateMenu()` in `main.ts`:
    - When `grid` CLI is installed, continue supporting `grid desktop status` / `grid desktop update` OR fall back seamlessly to direct GitHub Releases check (`https://api.github.com/repos/shllai/grid/releases/latest`, overridable via `GRID_DESKTOP_UPDATE_URL` for offline/isolated E2E tests, throttled to 1h, comparing against `app.getVersion()`).
    - When `grid` CLI is NOT installed (clean Mac / standalone desktop install), `refreshUpdateMenu()` checks GitHub Releases directly via Electron `net.fetch` (5s timeout, no CLI invocation) and `Restart to Update` / `Download Update (vX.Y.Z)…` opens the validated `https://github.com/shllai/grid/releases/...` asset download URL via `shell.openExternal` (with clear in-app confirmation/instructions for replacing `Grid.app` / AppImage — never shelling out to a missing `grid` binary).
- **Standalone install & update documentation (`docs/site/install.md`)**:
  - Document installing `Grid.app` (macOS DMG), `grid-desktop` (Linux AppImage), and Windows installer directly from `https://github.com/shllai/grid/releases/latest` without installing the `grid` CLI or `gridd`.
  - Document standalone update path (in-app menu check & download without CLI) and explicit SSH tunnel prerequisites (OpenSSH client, key-based / `ssh-agent` / `~/.ssh/config`, `known_hosts` verification).
- **Independent app update against a compatible older server**:
  - Add automated E2E verification connecting the packaged desktop app (`api` `[1, 1]`) against a simulated compatible older `gridd` (both older `version` string with `api: {current: 1, min: 1, max: 1}` AND legacy pre-negotiation `/api/health` omitting `api`) while another window stays connected to a current `gridd`.

### 8. Verification & Evidence (Isolated Fixtures Only — Zero Live Workspace Impact)

- **Unit tests**:
  - Desktop (`node --test`): `ssh-tunnel.test.ts`, `deep-link.test.ts`, `bundled-ui.test.ts` (CSP + confinement), `popout.test.ts` (pure-Grid routes), `web-proxy.test.ts` (SSH-tunneled remote mode), `local-daemon.test.ts` (supervised `gridd` + absent install), `hosts-yaml.test.ts` & `hosts.test.ts` (concurrent locking + two-way sync + `sshTunnel` isolation + `default_host` preservation), `update-check.test.ts` (standalone GitHub release parsing & asset selection).
  - Frontend (`vitest`): `host-connection.test.ts` (`auth_required` + in-memory token isolation), `instance-accent.test.ts` (host-scoped echo), `compose-draft-store.test.ts` (host-scoped drafts/history), `code-surface.test.tsx`, `artifact-preview-modal.test.tsx`, `bundled-host-status.test.tsx`.
  - Backend (`go test -race`): `internal/hosts` concurrent lock compatibility with Desktop's `.wlock` sidecar.
- **Electron E2E (`app/desktop/tests/e2e/`)** on isolated fixtures (throwaway `XDG_STATE_HOME`, `GRID_CONFIG_DIR`, `userData`, private `gridd` + `gmuxd` instances, loopback SSH-tunnel stub/sshd fixture):
  - Cold start without local daemon (empty PATH / no `grid` or `gridd` binary), add direct VM and SSH-tunneled VM, verify zero local CLI invocations.
  - Route code-server (`/code/`), guest tiles (with cross-host cookie/storage & preload-free isolation), GUI (`/ws/gui/host`), previews (`/present/`, `/proxy/`), and evaluation links (`/api/plans/{id}/artifacts/...`).
  - Preserve host selection, app prefs, deep links (`grid://` & canonical URLs), navigation history, and pure-Grid popouts (with guest adoption).
  - Login recovery (`401` → token entry → connect, zero token leak to `hosts.yaml`, `localStorage`, other host, or guest tile).
  - Disconnected host & removed host recovery while other hosts/windows stay connected and interactive; reconnect restores selected workspace without leaking credentials, compose input, or history.
  - Local server controls working while local API is down (supervised `gridd` stop/start/restart/diagnose fixture) and graceful absence when local server is not installed.
  - Two-way `hosts.yaml` add/edit/rename/remove with Go `grid hosts` CLI and no local daemon, concurrent write preservation, and CLI `default_host` isolation while browsing different hosts in Desktop.
  - Independent app update check (standalone `GRID_DESKTOP_UPDATE_URL` fixture without CLI) and compatibility against an older server while another window stays connected.
  - Continued VM activity after app exit: launch process in remote `gmuxd` terminal, quit `Grid.app`, verify local tunnel exits while remote `gridd`/`gmuxd`/shell PIDs remain alive and producing output, relaunch `Grid.app` and verify reconnect shows continued activity.
- **Shell PR Evidence (`just demo`)**:
  - Dedicated shell demo spec under `app/desktop/tests/demo/` recording the packaged Electron shell on Xvfb (`just demo <name>`), plus explicit macOS-only caveat note per Constitution § PR Evidence for macOS-only shell behaviors (⌘ chords, traffic lights, macOS menu bar / LaunchAgent live GUI domain).

## Affected Memory

- `hexokit/desktop-shell`: (modify) Document default packaged-UI activation, bound-host iframe CSP & resource routing (`/code/`, `/present/`, `/proxy/`, `/files/`, `/api/plans/*/artifacts/*`, `/ws/gui/*`), standalone app-owned SSH tunnels (`ssh-tunnel.ts`), `grid://` & canonical deep links (`deep-link.ts`), pure-Grid popout routes (`popout.ts`), `auth_required` in-memory login recovery, supervised `gridd` offline local controls & clean-Mac absence, cross-process `hosts.yaml` locking, and CLI-free standalone GitHub Release update checks/downloads.
- `hexokit/hosts`: (modify) Document cross-process `.wlock` sidecar locking shared between Go `internal/hosts.Update` and Desktop `src/hosts-yaml.ts`, confirming concurrent CLI + Desktop mutations preserve `default_host`, entries, and credential rejection with no local daemon.
- `hexokit/ui/routes-and-shell`: (modify) Document `HostConnection` `auth_required` status, host-scoped in-memory auth tokens, expanded `BundledHostStatus` recovery controls (direct/SSH add, edit, retry, login recovery, local controls, remove), and host-scoped `localStorage` isolation (`instance-accent`, compose drafts/history, palette MRU).
- `hexokit/ui/lenses-and-layout`: (modify) Document bundled-mode URL resolution for `CodeSurface` (`/code/`), `ArtifactPreviewModal` & evaluation links (`/present/`, `/files/`, `/proxy/`, `/api/plans/*/artifacts/*`), `GridWebviewSurface`, and `GridGUISurface`.
- `hexokit/build-and-release`: (modify) Document standalone desktop installation and CLI-free update path from `shllai/grid` GitHub Releases.

## Impact

- **Desktop shell (`app/desktop/src/`)**: `bundled-ui.ts`, `main.ts`, `preload.ts`, `prefs.ts`, `hosts.ts`, `hosts-yaml.ts`, `web-proxy.ts`, `popout.ts`, `local-daemon.ts`, `recover.ts`, `menu.ts`, `update-check.ts`, `welcome/welcome.html`, `welcome/welcome.ts`, plus new electron-free modules `ssh-tunnel.ts` and `deep-link.ts` and their unit/E2E/demo tests (`app/desktop/tests/e2e/`, `app/desktop/tests/demo/`).
- **Frontend (`app/frontend/src/`)**: `lib/host-connection.ts`, `instance-accent.ts`, `lib/compose-draft-store.ts`, `lib/palette/mru.ts`, `contexts/session-context.tsx`, `components/code-surface.tsx`, `components/grid/surfaces/grid-vscode-surface.tsx`, `components/grid/surfaces/grid-webview-surface.tsx`, `components/grid/surfaces/grid-surface-state-overlay.tsx`, `components/plan/artifact-preview-modal.tsx`, `components/desktop-shell/bundled-host-status.tsx`, `components/settings-remote-panel.tsx`, `components/settings-linear-auth.tsx`, `components/settings-dialog.tsx`, `components/top-bar.tsx`, `components/grid/grid-workspace-page.tsx`, `lib/shell.ts`.
- **Backend (`app/backend/`)**: `internal/hosts/store.go` (backward-compatible `.wlock` atomic lock-dir coordination alongside `hosts.yaml.lock` so Go CLI and Desktop Shell serialize concurrent writes safely without native Node addons).
- **Packaging & Docs**: `app/desktop/electron-builder.yml` (protocol registration for `grid://` if added), `docs/site/install.md` (standalone desktop install, CLI-free update path, SSH tunnel prerequisites).
- **No breaking changes to**: `state.db` schema, HMXP v1 wire format, `hosts.yaml` schema v1, or `grid serve` transition entrypoint.

## Open Questions

None — all requirements, invariants, security boundaries, and architecture constraints are determined by the SHL-175 issue brief, upstream SHL-172/SHL-173 contracts, and the Grid Constitution.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Confident | Make bundled UI (`grid-app://ui/`) the default when staged `dist/ui/index.html` is present (`DEFAULT_BUNDLED_UI = true`), preserving `--no-bundled-ui` / `GRID_DESKTOP_BUNDLED_UI=0` / `prefs.ui.bundledUi: false` fallback and graceful viewer fallback when `dist/ui/` is unstaged | SHL-175 completes the remaining navigation, resource, and recovery gaps that kept SHL-173 opt-in, directly serving the plan goal of running packaged Grid.app against headless `gridd` hosts while keeping transition rollback trivial | S:75 R:85 A:80 D:75 |
| 2 | Certain | Implement standalone SSH tunnels in Electron main (`ssh-tunnel.ts`) via system OpenSSH `ssh` (`spawn` with argv array, `BatchMode=yes`, `ExitOnForwardFailure=yes`, ephemeral `127.0.0.1` local port), storing tunnel config strictly in desktop-only `hosts.json` (never `hosts.yaml`, zero credentials) and routing guest tiles as remote `/ws/tunnel` proxy mode | Satisfies Constitution I (no shell strings), SHL-175 clean-Mac connectivity without local CLI/`gridd`, credential exclusion from `hosts.yaml`, and remote localhost resolution inside web-tile guests | S:85 R:80 A:85 D:80 |
| 3 | Certain | Coordinate concurrent `hosts.yaml` mutations between Go `internal/hosts` and Electron `hosts-yaml.ts` via an atomic sidecar lock directory (`hosts.yaml.wlock` via `mkdir`/`mkdirSync` with owner PID/timestamp stale recovery) acquired alongside Go's existing `flock` on `hosts.yaml.lock` | Electron `app/desktop` has zero runtime dependencies (`npmRebuild: false`) and macOS lacks a standard `flock(1)` CLI; atomic `mkdir` works identically across Go and Node on macOS/Linux/Windows while keeping full compatibility with older Go binaries | S:80 R:85 A:90 D:80 |
| 4 | Certain | Route `/code/*`, `/present/*`, `/files/*`, `/proxy/*`, and `/api/plans/{id}/artifacts/*` via `resolveHostHttpUrl`, setting `frame-src http: https:` for bound host views (keeping `frame-src 'none'` on offline views) backed by main-process `webRequest.onBeforeRequest` origin confinement | Closes SHL-173's deferred `/code/` CSP caveat and enables previews and evaluation links in bundled mode while preventing cross-host or arbitrary-origin iframe embedding | S:85 R:80 A:85 D:80 |
| 5 | Confident | Handle HTTP `401` login/auth recovery via a new `auth_required` state in `HostConnection` + `BundledHostStatus` backed by a strictly in-memory, per-host bearer token store injected only on requests to that bound host's origin (never persisted to `hosts.yaml`/`localStorage` or exposed to guests) | Matches `api/auth.go`'s `GRID_API_TOKEN` `401 Unauthorized` contract, guarantees zero credential leakage into `hosts.yaml` or across hosts/guests, and recovers cleanly on reconnect | S:75 R:80 A:80 D:70 |
| 6 | Certain | Extend `local-daemon.ts` and `main.ts` to prefer SHL-172's OS-supervised `gridd` (`grid daemon supervise` `status`, `start`, `stop`, `restart`, `diagnose --json`) when registered, fall back to legacy `grid daemon`, never rely on local HTTP API for lifecycle controls, and degrade silently/optionally when neither `grid` nor `gridd` is installed | Directly satisfies SHL-175's requirement that local service controls work while the local API is down and stay optional/graceful on a clean Mac without local `gridd` | S:80 R:80 A:85 D:75 |
| 7 | Certain | Support CLI-free standalone desktop updates in `update-check.ts` and `main.ts` by querying `shllai/grid` GitHub Releases API directly (throttled 1h, semver compare, `GRID_DESKTOP_UPDATE_URL` test seam) and opening the platform asset download URL via `shell.openExternal` when `grid` CLI is absent (retaining `grid desktop update` when CLI is installed) | Provides a complete standalone desktop install and update path usable without installing the CLI while preserving existing CLI-managed updates | S:80 R:85 A:80 D:75 |
| 8 | Certain | Expand `app/desktop/src/popout.ts` `parsePopoutPayload` to accept pure-Grid `/workspace/<ws>[/<tab>]?pop=...` routes (in addition to legacy `/<server>/<window>?pop=...`) and namespace per-host `localStorage` keys (`instance-accent`, `compose-draft-store`, `palette/mru`, selected workspace) through `hostStorageKey` | Fixes pure-Grid popouts in bundled mode and guarantees reconnects and host switches never leak accent colors, compose input, or history between hosts | S:85 R:90 A:90 D:90 |

8 assumptions (6 certain, 2 confident, 0 tentative, 0 unresolved).
