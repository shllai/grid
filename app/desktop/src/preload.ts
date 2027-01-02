/**
 * Sandboxed preload — the only bridge between renderer pages and the main
 * process. Exposes `window.gridShell`:
 *
 *   - `version` / `platform`: readable by EVERY page (including pages loaded
 *     from registered rk servers) — this is the SPA's shell-detection seam
 *     (`app/frontend/src/lib/shell.ts`).
 *   - `servers`: list/switch/add/addDirect/reorder/remove/rename invokers for
 *     the SPA command palette and titlebar-strip host switcher. The group
 *     name and its `servers:*` channels are the web SPA's contract and keep
 *     their server naming (the entries are hosts — rk instances — shell-side).
 *     Privileged for registered host origins AND the welcome page — main.ts
 *     gates every `servers:*` handler on the sender frame (the navigation
 *     allowlist), so any other sender gets a rejection.
 *   - `badge`: the SPA's waiting-agent-count report (`badge:set`) driving the
 *     dock/taskbar badge. Gated exactly like `servers:*` (registered host
 *     origins + welcome) main-side; payloads are validated in main.
 *   - `windows`: `newWindow()`/`close()` invokers for `shell:new-window`
 *     (duplicates the sender's window) and `shell:close-window` (closes the
 *     sender's window), plus `popout({route, width?, height?})` for
 *     `shell:popout` (opens the `?pop=` route as a same-host shell window —
 *     the SPA's Pop out verb; additive, so older shells narrow to no-Pop-out
 *     via `canShellPopout`). Gated like `servers:*`.
 *   - `accent`: the SPA's raw instance-accent report (`accent:set`, a strict
 *     hex string) persisted per host for the switcher's edge bars — the
 *     full-strength color the theme-color meta's 35% titlebar blend cannot
 *     carry. Gated and validated exactly like `badge:*` main-side.
 *   - `nameplate`: the SPA's report (`nameplate:set`, `{machine?, os?,
 *     agents?}`, strictly validated main-side) of its host's identity for the
 *     strip's hover preview of a background host; joined into `servers:list`.
 *     Gated and view-resolved exactly like `badge:*`.
 *   - `canonicalUrl`: the SPA's report (`canonical-url:set`, `""` or strict
 *     `http(s)` origin) of its host's live Tailscale canonical URL for
 *     self/duplicate dedupe, `hosts.yaml` sync, and cross-host copy/share.
 *     Gated and view-resolved exactly like `accent:*`.
 *   - `hosts`: local machine's `hosts.yaml`-backed host-list contract
 *     (`hosts:list`, `hosts:add`, `hosts:remove`, `hosts:switch`,
 *     `hosts:configure`, `hosts:open-path`, `hosts:probe`, `hosts:check`,
 *     `hosts:prefetch`, `hosts:create-page`, `onOpenSettings`, `onNavigate`,
 *     `onChanged`) for Settings → Remote → Other hosts (`scope="app"`) and
 *     isolated cross-host workspace actions, providing CORS-free main-process
 *     probing, non-switching add, offline-with-name registration, warm/cold
 *     route navigation, per-host session prefetch/page creation, and drift
 *     checks. Gated like `servers:*`.
 *   - `prefs`: the desktop app's strip and viewer preferences. Main validates
 *     `set(key, value)` and `seed(entries)`, and seeds only absent viewer keys.
 *     `get` and both change subscriptions carry the shared snapshot.
 *     `onViewerChange` signals support for notifications and quake opacity.
 *     Gated like `servers:*`.
 *   - `view`: subscribes to the app zoom level (`onZoomChanged`) and asks the
 *     shell to step it (`change("in" | "out" | "reset")` → `view:zoom-change`,
 *     gated and validated main-side; main keeps the step size and clamping).
 *     Additive: an older shell lacks `change`, and the SPA narrows its presence
 *     before rendering zoom buttons.
 *   - `power`: subscribes to OS sleep / lock-screen transitions (`onChange` on
 *     `power:changed`, carrying `{ suspended: boolean }`) so `RelayMux`
 *     immediately suspends terminal streams before sleep/lock and suppresses
 *     macOS Dark Wake reconnects. Additive: older shells lack the group.
 *   - `web`: the web tile's native engine — create/destroy/park/bounds/
 *     visible/load/reload plus the parity invokers back/forward/find/
 *     stopFind/zoom/chords/devtools for the `web:*` channels, the per-host
 *     load-mode query `mode` (`web:mode` — additive; the SPA narrows it
 *     separately, so older shells without it read as `legacy`), and
 *     `onEvent` on the `web:event` relay. `create` takes an optional
 *     retention identity — an SPA-computed opaque string naming "this web
 *     tab as shown in this desktop window"; main ADOPTS a parked guest whose
 *     identity matches instead of creating a new view — and `park`
 *     (`web:park`) retains the guest hidden on tile unmount instead of
 *     destroying it; both are additive within the group, and an SPA that
 *     never sends an identity simply never parks. Additive: older SPAs never
 *     call it; the SPA narrows the group's presence before use. Privileged
 *     main-side for registered-host views only (isHostsSender + a host view +
 *     tabKey membership under the sender).
 *   - `__welcome`: IPC invokers used by the welcome page only. They are
 *     exposed everywhere but privileged NOWHERE except the welcome page —
 *     every `welcome:*` handler in main.ts verifies `event.senderFrame.url`
 *     against the welcome file:// URL, so host-loaded pages calling these
 *     get a rejection, never a privileged action.
 *   - `__daemon`: local-daemon invokers (status/start/restart/stop) for the
 *     welcome and dead-host pages — exposed everywhere but privileged only
 *     for those shell-owned pages by main-side sender-frame checks. Every
 *     daemon action is explicit; the shell never auto-starts anything.
 *   - `__recover`: recover-mode state, one-shot host health, and this-host
 *     actions. Main resolves the host and kind from the sender view, never
 *     renderer query parameters or a renderer-supplied host id.
 *
 * The shell version arrives via `additionalArguments` (sandboxed preloads
 * read `process.argv`), keeping `app.getVersion()` out of renderer reach.
 */
import { contextBridge, ipcRenderer } from "electron";

const VERSION_ARG_PREFIX = "--grid-shell-version=";
const PRODUCT_ARG_PREFIX = "--grid-shell-product=";
const CLI_ARG_PREFIX = "--grid-shell-cli=";
const PORT_ARG_PREFIX = "--grid-shell-port=";

function shellArg(prefix: string, fallback: string): string {
  const arg = process.argv.find((a) => a.startsWith(prefix));
  return arg ? arg.slice(prefix.length) : fallback;
}

function shellDefaultPort(): number {
  const parsed = Number(shellArg(PORT_ARG_PREFIX, "6133"));
  return Number.isInteger(parsed) && parsed > 0 && parsed <= 65535 ? parsed : 6133;
}

// Buffer the latest main-initiated `hosts:navigate` payload if it arrives
// after main-frame load commits but before the SPA's root layout mounts its
// `onNavigate` listener, then flush on subscription.
const navigateListeners = new Set<(payload: unknown) => void>();
let pendingNavigatePayload: unknown;
let hasPendingNavigate = false;

ipcRenderer.on("hosts:navigate", (_event: unknown, payload: unknown): void => {
  if (navigateListeners.size === 0) {
    pendingNavigatePayload = payload;
    hasPendingNavigate = true;
    return;
  }
  for (const listener of navigateListeners) listener(payload);
});

const deepLinkErrorListeners = new Set<(payload: unknown) => void>();
let pendingDeepLinkErrorPayload: unknown;
let hasPendingDeepLinkError = false;

ipcRenderer.on("deeplink:error", (_event: unknown, payload: unknown): void => {
  if (deepLinkErrorListeners.size === 0) {
    pendingDeepLinkErrorPayload = payload;
    hasPendingDeepLinkError = true;
    return;
  }
  for (const listener of deepLinkErrorListeners) listener(payload);
});

contextBridge.exposeInMainWorld("gridShell", {
  version: shellArg(VERSION_ARG_PREFIX, "0.0.0"),
  platform: process.platform,
  productName: shellArg(PRODUCT_ARG_PREFIX, "Grid"),
  cliName: shellArg(CLI_ARG_PREFIX, "grid"),
  defaultPort: shellDefaultPort(),
  host: {
    get: (): Promise<unknown> => ipcRenderer.invoke("host:binding"),
    setAuthToken: (hostId: string, token: string | null): Promise<unknown> =>
      ipcRenderer.invoke("host:set-auth-token", { hostId, token }),
    onChanged: (handler: (payload: unknown) => void): (() => void) => {
      const listener = (_event: unknown, payload: unknown): void => handler(payload);
      ipcRenderer.on("host:binding-changed", listener);
      return () => ipcRenderer.removeListener("host:binding-changed", listener);
    },
  },
  servers: {
    list: (): Promise<unknown> => ipcRenderer.invoke("servers:list"),
    switch: (id: string): Promise<unknown> => ipcRenderer.invoke("servers:switch", id),
    add: (): Promise<unknown> => ipcRenderer.invoke("servers:add"),
    // addDirect: the SPA's in-place Add Host dialog — main pings and persists
    // in one invoke and returns the structured error the dialog renders
    // inline. Additive like every sibling: older SPAs never call it.
    addDirect: (name: string, url: string): Promise<unknown> =>
      ipcRenderer.invoke("servers:add-direct", { name, url }),
    reorder: (id: string, toIndex: number): Promise<unknown> =>
      ipcRenderer.invoke("servers:reorder", { id, toIndex }),
    remove: (id: string): Promise<unknown> => ipcRenderer.invoke("servers:remove", id),
    removeConfirmed: (id: string): Promise<unknown> =>
      ipcRenderer.invoke("servers:remove-confirmed", id),
    setUrl: (id: string, url: string): Promise<unknown> =>
      ipcRenderer.invoke("servers:set-url", { id, url }),
    rename: (id: string, name: string): Promise<unknown> =>
      ipcRenderer.invoke("servers:rename", { id, name }),
    // Payload-free push: the host list's projection changed (store mutation,
    // badge/nameplate/accent report, window host switch) — the strip
    // refetches `list`. Returns the unsubscribe.
    onChanged: (handler: () => void): (() => void) => {
      const listener = (): void => handler();
      ipcRenderer.on("servers:changed", listener);
      return () => ipcRenderer.removeListener("servers:changed", listener);
    },
    // This view's host was just attached over another host's view in its
    // window: `{ previousId }` lets the strip slide the light from the
    // previous square. Returns the unsubscribe.
    onAttached: (handler: (payload: unknown) => void): (() => void) => {
      const listener = (_event: unknown, payload: unknown): void => handler(payload);
      ipcRenderer.on("strip:attached", listener);
      return () => ipcRenderer.removeListener("strip:attached", listener);
    },
  },
  badge: {
    set: (count: number, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("badge:set", hostId !== undefined ? { count, hostId } : count),
  },
  windows: {
    // shell:new-window — duplicates the sender's window (same host, same
    // route, fresh independent view). Consumed by the SPA's ⌘N binding.
    // Gated main-side exactly like `servers:*` (registered host origins +
    // welcome).
    newWindow: (): Promise<unknown> => ipcRenderer.invoke("shell:new-window"),
    // shell:close-window — closes the SENDER's window (the SPA's ⇧⌘W
    // binding; NOT the focused-window seam the menu's Close Window rides).
    // Gated exactly like `shell:new-window`.
    close: (): Promise<unknown> => ipcRenderer.invoke("shell:close-window"),
    // shell:popout — opens a validated `?pop=` route as a same-host shell
    // window and resolves its window id. Gated exactly like
    // `shell:new-window`; the payload shape is validated main-side.
    popout: (payload: { route: string; width?: number; height?: number; hostId?: string }): Promise<unknown> =>
      ipcRenderer.invoke("shell:popout", payload),
  },
  accent: {
    set: (hex: string, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("accent:set", hostId !== undefined ? { hex, hostId } : hex),
  },
  nameplate: {
    set: (report: { machine?: string; os?: string; agents?: number; hostId?: string }): Promise<unknown> =>
      ipcRenderer.invoke("nameplate:set", report),
  },
  canonicalUrl: {
    set: (url: string, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("canonical-url:set", hostId !== undefined ? { url, hostId } : url),
  },
  hostIdentity: {
    set: (payload: { displayName: string; hasInstanceName?: boolean; hostId?: string }): Promise<unknown> =>
      ipcRenderer.invoke("host-identity:set", payload),
  },
  tailscale: {
    expectRename: (expectedOrigin: string, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke(
        "tailscale:expect-rename",
        hostId !== undefined ? { expectedOrigin, hostId } : expectedOrigin,
      ),
    localStatus: (): Promise<unknown> => ipcRenderer.invoke("tailscale:local-status"),
    localEnable: (enabled: boolean): Promise<unknown> =>
      ipcRenderer.invoke("tailscale:local-enable", enabled),
    localRetry: (): Promise<unknown> => ipcRenderer.invoke("tailscale:local-retry"),
  },
  hosts: {
    list: (): Promise<unknown> => ipcRenderer.invoke("hosts:list"),
    add: (payload: { url: string; name?: string; switchToHost?: boolean }): Promise<unknown> =>
      ipcRenderer.invoke("hosts:add", payload),
    remove: (id: string): Promise<unknown> => ipcRenderer.invoke("hosts:remove", id),
    switch: (id: string): Promise<unknown> => ipcRenderer.invoke("hosts:switch", id),
    configure: (id: string): Promise<unknown> => ipcRenderer.invoke("hosts:configure", id),
    openPath: (hostId: string, path: string): Promise<unknown> =>
      ipcRenderer.invoke("hosts:open-path", { hostId, path }),
    setUrl: (id: string, url: string): Promise<unknown> =>
      ipcRenderer.invoke("hosts:set-url", { id, url }),
    replaceIdentity: (id: string): Promise<unknown> =>
      ipcRenderer.invoke("hosts:replace-identity", id),
    dismissRetiredSsh: (target?: string): Promise<unknown> =>
      ipcRenderer.invoke("hosts:dismiss-retired-ssh", target),
    probe: (url: string): Promise<unknown> => ipcRenderer.invoke("hosts:probe", url),
    check: (ids?: string[]): Promise<unknown> => ipcRenderer.invoke("hosts:check", ids),
    prefetch: (hostId: string): Promise<unknown> => ipcRenderer.invoke("hosts:prefetch", hostId),
    createPage: (payload: {
      hostId: string;
      title?: string;
      select?: boolean;
      tab: {
        kind: "terminal";
        title?: string;
        terminal?: {
          spawn?: {
            cwd?: string;
            argv?: string[];
            env?: Record<string, string>;
            cols?: number;
            rows?: number;
          };
        };
      };
    }): Promise<unknown> => ipcRenderer.invoke("hosts:create-page", payload),
    onOpenSettings: (handler: (payload: unknown) => void): (() => void) => {
      const listener = (_event: unknown, payload: unknown): void => handler(payload);
      ipcRenderer.on("hosts:open-settings", listener);
      return () => ipcRenderer.removeListener("hosts:open-settings", listener);
    },
    onNavigate: (handler: (payload: unknown) => void): (() => void) => {
      navigateListeners.add(handler);
      if (hasPendingNavigate) {
        const queued = pendingNavigatePayload;
        pendingNavigatePayload = undefined;
        hasPendingNavigate = false;
        queueMicrotask(() => {
          if (navigateListeners.has(handler)) handler(queued);
        });
      }
      return () => {
        navigateListeners.delete(handler);
      };
    },
    onChanged: (handler: () => void): (() => void) => {
      const listener = (): void => handler();
      ipcRenderer.on("servers:changed", listener);
      return () => ipcRenderer.removeListener("servers:changed", listener);
    },
  },
  deeplink: {
    open: (url: string): Promise<unknown> => ipcRenderer.invoke("deeplink:open", url),
    onPromptOpen: (handler: () => void): (() => void) => {
      const listener = (): void => handler();
      ipcRenderer.on("deeplink:prompt-open", listener);
      return () => ipcRenderer.removeListener("deeplink:prompt-open", listener);
    },
    onError: (handler: (payload: unknown) => void): (() => void) => {
      deepLinkErrorListeners.add(handler);
      if (hasPendingDeepLinkError) {
        const queued = pendingDeepLinkErrorPayload;
        pendingDeepLinkErrorPayload = undefined;
        hasPendingDeepLinkError = false;
        queueMicrotask(() => {
          if (deepLinkErrorListeners.has(handler)) handler(queued);
        });
      }
      return () => {
        deepLinkErrorListeners.delete(handler);
      };
    },
  },
  transport: {
    getStatus: (): Promise<unknown> => ipcRenderer.invoke("transport:status"),
    refresh: (): Promise<unknown> => ipcRenderer.invoke("transport:refresh"),
    onStatusChanged: (handler: (payload: unknown) => void): (() => void) => {
      const listener = (_event: unknown, payload: unknown): void => handler(payload);
      ipcRenderer.on("transport:status-changed", listener);
      return () => ipcRenderer.removeListener("transport:status-changed", listener);
    },
    onReconnect: (handler: (payload: unknown) => void): (() => void) => {
      const listener = (_event: unknown, payload: unknown): void => handler(payload);
      ipcRenderer.on("transport:reconnect", listener);
      return () => ipcRenderer.removeListener("transport:reconnect", listener);
    },
  },
  prefs: {
    get: (): Promise<unknown> => ipcRenderer.invoke("prefs:get"),
    set: (key: string, value: unknown): Promise<unknown> =>
      ipcRenderer.invoke("prefs:set", { key, value }),
    seed: (entries: unknown): Promise<unknown> => ipcRenderer.invoke("prefs:seed", entries),
    onChange: (handler: (payload: unknown) => void): (() => void) => {
      const listener = (_event: unknown, payload: unknown): void => handler(payload);
      ipcRenderer.on("prefs:changed", listener);
      return () => ipcRenderer.removeListener("prefs:changed", listener);
    },
    onViewerChange: (handler: (payload: unknown) => void): (() => void) => {
      const listener = (_event: unknown, payload: unknown): void => handler(payload);
      ipcRenderer.on("prefs:viewer-changed", listener);
      return () => ipcRenderer.removeListener("prefs:viewer-changed", listener);
    },
  },
  view: {
    onZoomChanged: (handler: (level: unknown) => void): (() => void) => {
      const listener = (_event: unknown, level: unknown): void => handler(level);
      ipcRenderer.on("view:zoom-changed", listener);
      return () => ipcRenderer.removeListener("view:zoom-changed", listener);
    },
    change: (step: "in" | "out" | "reset"): Promise<unknown> =>
      ipcRenderer.invoke("view:zoom-change", step),
  },
  web: {
    // create: `identity` is the optional retention identity (see the group
    // doc above) — undefined is dropped by the IPC clone, so older call
    // shapes stay intact.
    create: (tabKey: string, url: string, identity?: string, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("web:create", { tabKey, url, identity, ...(hostId !== undefined ? { hostId } : {}) }),
    destroy: (tabKey: string, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("web:destroy", { tabKey, ...(hostId !== undefined ? { hostId } : {}) }),
    park: (tabKey: string, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("web:park", { tabKey, ...(hostId !== undefined ? { hostId } : {}) }),
    bounds: (
      tabKey: string,
      x: number,
      y: number,
      width: number,
      height: number,
      hostId?: string,
    ): Promise<unknown> =>
      ipcRenderer.invoke("web:bounds", { tabKey, x, y, width, height, ...(hostId !== undefined ? { hostId } : {}) }),
    visible: (tabKey: string, visible: boolean, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("web:visible", { tabKey, visible, ...(hostId !== undefined ? { hostId } : {}) }),
    load: (tabKey: string, url: string, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("web:load", { tabKey, url, ...(hostId !== undefined ? { hostId } : {}) }),
    reload: (tabKey: string, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("web:reload", { tabKey, ...(hostId !== undefined ? { hostId } : {}) }),
    back: (tabKey: string, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("web:back", { tabKey, ...(hostId !== undefined ? { hostId } : {}) }),
    forward: (tabKey: string, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("web:forward", { tabKey, ...(hostId !== undefined ? { hostId } : {}) }),
    find: (
      tabKey: string,
      text: string,
      forward: boolean,
      findNext: boolean,
      hostId?: string,
    ): Promise<unknown> =>
      ipcRenderer.invoke("web:find", {
        tabKey,
        text,
        forward,
        findNext,
        ...(hostId !== undefined ? { hostId } : {}),
      }),
    stopFind: (tabKey: string, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("web:stop-find", { tabKey, ...(hostId !== undefined ? { hostId } : {}) }),
    zoom: (tabKey: string, factor: number, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("web:zoom", { tabKey, factor, ...(hostId !== undefined ? { hostId } : {}) }),
    chords: (tabKey: string, chords: unknown, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("web:chords", { tabKey, chords, ...(hostId !== undefined ? { hostId } : {}) }),
    devtools: (tabKey: string, hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("web:devtools", { tabKey, ...(hostId !== undefined ? { hostId } : {}) }),
    // The host's web-tile load mode (`direct`/`proxy`/`legacy`). Additive:
    // the SPA narrows this invoker's presence separately from the group, so
    // an older shell without it reads as `legacy` — today's behavior.
    mode: (hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("web:mode", hostId !== undefined ? { hostId } : undefined),
    // Returns the unsubscribe — a subscription that cannot be dropped leaks a
    // listener per engine mount, and every relayed event then fires N times.
    onEvent: (handler: (payload: unknown) => void): (() => void) => {
      const listener = (_event: unknown, payload: unknown): void => handler(payload);
      ipcRenderer.on("web:event", listener);
      return () => ipcRenderer.removeListener("web:event", listener);
    },
  },
  power: {
    onChange: (handler: (payload: unknown) => void): (() => void) => {
      const listener = (_event: unknown, payload: unknown): void => handler(payload);
      ipcRenderer.on("power:changed", listener);
      return () => ipcRenderer.removeListener("power:changed", listener);
    },
  },
  localDaemon: {
    status: (): Promise<unknown> => ipcRenderer.invoke("local-daemon:status"),
    start: (): Promise<unknown> => ipcRenderer.invoke("local-daemon:start"),
    restart: (): Promise<unknown> => ipcRenderer.invoke("local-daemon:restart"),
    stop: (): Promise<unknown> => ipcRenderer.invoke("local-daemon:stop"),
    lifecycle: (): Promise<unknown> => ipcRenderer.invoke("local-daemon:lifecycle"),
    onLifecycle: (handler: (payload: unknown) => void): (() => void) => {
      const listener = (_event: unknown, payload: unknown): void => handler(payload);
      ipcRenderer.on("local-daemon:lifecycle", listener);
      return () => ipcRenderer.removeListener("local-daemon:lifecycle", listener);
    },
    getAutoStart: (): Promise<unknown> => ipcRenderer.invoke("local-daemon:get-auto-start"),
    setAutoStart: (enabled: boolean): Promise<unknown> =>
      ipcRenderer.invoke("local-daemon:set-auto-start", enabled),
  },
  updates: {
    check: (): Promise<unknown> => ipcRenderer.invoke("updates:check"),
    trigger: (): Promise<unknown> => ipcRenderer.invoke("updates:trigger"),
  },
  gridV2: {
    setState: (payload: unknown): Promise<unknown> =>
      ipcRenderer.invoke("grid-v2:state:set", payload),
    getState: (hostId?: string): Promise<unknown> =>
      ipcRenderer.invoke("grid-v2:state:get", hostId !== undefined ? { hostId } : {}),
    setTabAddress: (payload: unknown): Promise<unknown> =>
      ipcRenderer.invoke("grid-v2:tab-address:set", payload),
    validateMove: (payload: unknown): Promise<unknown> =>
      ipcRenderer.invoke("grid-v2:tab:validate-move", payload),
  },
  __welcome: {
    testHost: (url: string): Promise<unknown> =>
      ipcRenderer.invoke("welcome:test-host", url),
    addHost: (
      name: string,
      url: string,
      canonicalUrl?: string,
      hostId?: string,
      instanceColor?: string,
    ): Promise<unknown> =>
      ipcRenderer.invoke("welcome:add-host", { name, url, canonicalUrl, hostId, instanceColor }),
    cancel: (): Promise<unknown> => ipcRenderer.invoke("welcome:cancel"),
  },
  __daemon: {
    status: (): Promise<unknown> => ipcRenderer.invoke("daemon:status"),
    start: (): Promise<unknown> => ipcRenderer.invoke("daemon:start"),
    restart: (): Promise<unknown> => ipcRenderer.invoke("daemon:restart"),
    stop: (): Promise<unknown> => ipcRenderer.invoke("daemon:stop"),
  },
  __recover: {
    state: (): Promise<unknown> => ipcRenderer.invoke("recover:state"),
    hostHealth: (): Promise<unknown> => ipcRenderer.invoke("recover:host-health"),
    retry: (): Promise<unknown> => ipcRenderer.invoke("recover:retry"),
    useLocal: (autostart: boolean): Promise<unknown> =>
      ipcRenderer.invoke("recover:use-local", autostart),
    setUrl: (url: string): Promise<unknown> => ipcRenderer.invoke("recover:set-url", url),
    remove: (): Promise<unknown> => ipcRenderer.invoke("recover:remove"),
  },
});
