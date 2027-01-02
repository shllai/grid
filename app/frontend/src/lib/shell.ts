/**
 * Desktop-shell detection seam. The Electron viewer shell (`app/desktop`)
 * exposes `window.gridShell` from its sandboxed preload via contextBridge;
 * the SPA uses this module to detect it, read shell metadata, and drive the
 * shell's `servers` bridge group (list/switch the shell-registered rk
 * servers — the command palette's `Server: Switch to "<name>"` entries, the
 * first real shell-gated consumer). Future ⌘-tier keyboard bindings likewise
 * gate on `isShell()` (the browser-reserved ⌘ namespace is reachable only
 * inside the shell). The bridge is runtime-injected, so it is validated
 * structurally (type narrowing, no assertions) rather than trusted from a
 * type declaration; the bridge's privileged welcome namespace is never
 * leaked, and `servers:*` privilege is enforced shell-side (main process
 * sender gating), not here.
 */

import { getHealth, type HealthResponse } from "@/api/client";
import { getActiveHostConnection } from "@/lib/host-connection";
import type { HostTransportFailureClass } from "@/lib/host-workflows";
import { parseSettingsTab, type SettingsTab } from "@/lib/settings-address";
import { planRoutePath } from "@/lib/plan-address";
import { narrowTailscaleSignal, type TailscaleSignal } from "@/lib/tailscale-signal";
import type { TerminalLinkClassification } from "@/lib/terminal-links";
import type { AppZoomStep } from "./app-zoom";
import { parseStripPrefs, type StripEffect, type StripPrefs, type StoredStripMotion } from "./shell-strip";
import { parseViewerPrefs, type ViewerPrefs, type ViewerPrefKey, type ViewerPrefValue } from "./viewer-prefs";
import { daemonLoopbackOrigin, type WebNativeMode } from "./web-url";

export interface RunkitShell {
  version: string;
  platform: string;
}

export interface RetiredSshHostNotice {
  name: string;
  target: string;
  suggestedUrl?: string;
}

export interface HostIdConflictInfo {
  url: string;
  expectedHostId?: string;
  reportedHostId: string;
  existingHostId?: string;
  existingUrl?: string;
  reason: "mismatch" | "duplicate" | "matches_local";
}

/** A shell-registered Grid host, as reported by the `servers:list` / `hosts:list` bridge call. */
export interface ShellServer {
  id: string;
  name: string;
  url: string;
  active: boolean;
  /** Durable verified `host_<12>` when verified. */
  hostId?: string;
  /** True when `hostId` is verified; false for unverified offline entries. */
  verified?: boolean;
  /** True when this host is the CLI `default_host` in `hosts.yaml`. */
  isDefault?: boolean;
  /** The host's persisted instance accent hex (resolved from `instance_color`). */
  accentColor?: string;
  /** Raw `instance_color` token (`blue-3` or `#…`), when known. */
  instanceColor?: string;
  /** The host's cached waiting-agent count (newer shells; absent when the
   *  host has no live view or a zero count). */
  waiting?: number;
  /** The machine hostname the host's own SPA reported to the shell
   *  (nameplate hover preview; absent until that host has been visited). */
  machine?: string;
  /** The host's operating system (`runtime.GOOS`), as reported. */
  os?: string;
  /** The host's agent count, as reported. */
  agents?: number;
  /** True on the entry for the host THIS view shows — resolved shell-side
   *  from the asking view (absent on older shells; callers fall back to
   *  `active`). */
  current?: boolean;
  /** Canonical externally-reachable origin reported by the host, when known. */
  canonicalUrl?: string;
}

/** The bridge's `servers` group — thin IPC invokers resolving unknown shapes. */
interface ShellServersBridge {
  list: () => Promise<unknown>;
  switch: (id: string) => Promise<unknown>;
}

/** A `servers` group that also carries the optional `add` invoker (newer shells). */
interface ShellServersAddBridge extends ShellServersBridge {
  add: () => Promise<unknown>;
}

/** A `servers` group that also carries the optional `reorder` invoker (newer shells). */
interface ShellServersReorderBridge extends ShellServersBridge {
  reorder: (id: string, toIndex: number) => Promise<unknown>;
}

declare global {
  interface Window {
    /** Injected by the desktop shell's preload; absent in plain browsers. */
    gridShell?: unknown;
  }
}

function isRunkitShell(value: unknown): value is RunkitShell {
  if (typeof value !== "object" || value === null) return false;
  if (!("version" in value) || !("platform" in value)) return false;
  return typeof value.version === "string" && typeof value.platform === "string";
}

/**
 * Shell metadata when running inside the desktop shell, `null` in a plain
 * browser (or when the bridge is malformed). Returns a plain object — the
 * bridge's extra members (e.g. its welcome-page IPC namespace) are not leaked.
 */
export function shellInfo(): RunkitShell | null {
  const candidate = typeof window === "undefined" ? undefined : window.gridShell;
  if (!isRunkitShell(candidate)) return null;
  return { version: candidate.version, platform: candidate.platform };
}

/** True when the SPA is running inside the desktop shell. */
export function isShell(): boolean {
  return shellInfo() !== null;
}

function isServersBridge(value: unknown): value is ShellServersBridge {
  if (typeof value !== "object" || value === null) return false;
  if (!("list" in value) || !("switch" in value)) return false;
  return typeof value.list === "function" && typeof value.switch === "function";
}

/** The `servers` group when the bridge carries one — absent on older shells. */
function serversBridge(): ShellServersBridge | null {
  const candidate = typeof window === "undefined" ? undefined : window.gridShell;
  if (typeof candidate !== "object" || candidate === null) return null;
  if (!("servers" in candidate)) return null;
  return isServersBridge(candidate.servers) ? candidate.servers : null;
}

function isShellServer(value: unknown): value is ShellServer {
  if (typeof value !== "object" || value === null) return false;
  if (!("id" in value) || !("name" in value) || !("url" in value) || !("active" in value)) {
    return false;
  }
  return (
    typeof value.id === "string" &&
    typeof value.name === "string" &&
    typeof value.url === "string" &&
    typeof value.active === "boolean" &&
    // Optional fields are strict-when-present: the response comes from our
    // own shell, which omits fields rather than mistyping them — absence is
    // always valid (older shells), a wrong-typed present field rejects.
    (!("hostId" in value) || typeof value.hostId === "string") &&
    (!("verified" in value) || typeof value.verified === "boolean") &&
    (!("isDefault" in value) || typeof value.isDefault === "boolean") &&
    (!("accentColor" in value) || typeof value.accentColor === "string") &&
    (!("instanceColor" in value) || typeof value.instanceColor === "string") &&
    (!("waiting" in value) || typeof value.waiting === "number") &&
    (!("machine" in value) || typeof value.machine === "string") &&
    (!("os" in value) || typeof value.os === "string") &&
    (!("agents" in value) || typeof value.agents === "number") &&
    (!("current" in value) || typeof value.current === "boolean") &&
    (!("canonicalUrl" in value) || typeof value.canonicalUrl === "string")
  );
}

function isServersListOk(value: unknown): value is { ok: true; servers: ShellServer[] } {
  if (typeof value !== "object" || value === null) return false;
  if (!("ok" in value) || value.ok !== true) return false;
  if (!("servers" in value)) return false;
  return Array.isArray(value.servers) && value.servers.every(isShellServer);
}

/**
 * The shell-registered servers, or `null` in a plain browser, on an older
 * shell without the `servers` group, or on a rejected/malformed/denied
 * response. Never throws.
 */
export async function listShellServers(): Promise<ShellServer[] | null> {
  const bridge = serversBridge();
  if (!bridge) return null;
  let result: unknown;
  try {
    result = await bridge.list();
  } catch {
    return null;
  }
  return isServersListOk(result) ? result.servers : null;
}

/**
 * Switch the shell to a registered server (the shell then loads that server's
 * URL — a full page swap). Resolves `false` outside the shell or when the
 * shell rejects/denies the call. Never throws.
 */
export async function switchShellServer(id: string): Promise<boolean> {
  const bridge = serversBridge();
  if (!bridge) return false;
  let result: unknown;
  try {
    result = await bridge.switch(id);
  } catch {
    return false;
  }
  return (
    typeof result === "object" && result !== null && "ok" in result && result.ok === true
  );
}

/**
 * The `add` invoker is additive to the `servers` group (shells older than the
 * dropdown's `+ Add Host…` footer expose only list/switch), so it is narrowed
 * separately from `isServersBridge` — the group stays usable without it.
 */
function isServersAddBridge(bridge: ShellServersBridge): bridge is ShellServersAddBridge {
  return "add" in bridge && typeof Reflect.get(bridge, "add") === "function";
}

/** True when the shell can open its Add Host flow (`servers.add` present). */
export function canAddShellHost(): boolean {
  const bridge = serversBridge();
  return bridge !== null && isServersAddBridge(bridge);
}

/**
 * Ask the shell to open its Add Host flow — the welcome page in add mode, a
 * full page swap away from the SPA (the same path as the native
 * `Hosts → Add Host…` menu item). Resolves `false` in a plain browser, on an
 * older shell whose `servers` group lacks the `add` invoker, or when the
 * shell rejects/denies the call. Never throws.
 */
export async function addShellHost(): Promise<boolean> {
  const bridge = serversBridge();
  if (!bridge || !isServersAddBridge(bridge)) return false;
  let result: unknown;
  try {
    result = await bridge.add();
  } catch {
    return false;
  }
  return (
    typeof result === "object" && result !== null && "ok" in result && result.ok === true
  );
}

/** A `servers` group that also carries the optional `addDirect` invoker
 *  (shells newer than the SPA's in-place Add Host dialog). */
interface ShellServersAddDirectBridge extends ShellServersBridge {
  addDirect: (name: string, url: string) => Promise<unknown>;
}

/** The structured add-direct result — the dialog renders `error` inline. */
export type AddShellHostDirectResult = { ok: true } | { ok: false; error: string };

/**
 * `addDirect` is additive like its siblings (`setUrl`/`removeConfirmed`):
 * shells older than the in-place Add Host dialog lack it, and the strip's
 * `+ Add Host…` footer falls back to the `servers.add` welcome-page swap.
 * Narrowed separately from `isServersBridge` — the group stays usable
 * without it.
 */
function isServersAddDirectBridge(
  bridge: ShellServersBridge,
): bridge is ShellServersAddDirectBridge {
  return "addDirect" in bridge && typeof Reflect.get(bridge, "addDirect") === "function";
}

/** True when the shell can add a host in place (`servers.addDirect` present). */
export function canAddShellHostDirect(): boolean {
  const bridge = serversBridge();
  return bridge !== null && isServersAddDirectBridge(bridge);
}

/**
 * Add a host in place — the shell validates the URL, pings `/api/health`,
 * persists (a blank `name` derives from the ping's hostname), and switches
 * to the new host, all main-side in one invoke. Unlike the boolean siblings
 * this resolves a STRUCTURED result so the dialog can render the main-side
 * ping/validation error inline; a plain browser, an older shell, a malformed
 * response, and a rejected invoke all resolve `{ ok: false }` with a generic
 * error. Never throws.
 */
export async function addShellHostDirect(
  name: string,
  url: string,
): Promise<AddShellHostDirectResult> {
  const bridge = serversBridge();
  if (!bridge || !isServersAddDirectBridge(bridge)) {
    return { ok: false, error: "This desktop app cannot add hosts in place" };
  }
  let result: unknown;
  try {
    result = await bridge.addDirect(name, url);
  } catch {
    return { ok: false, error: "The desktop app did not answer" };
  }
  if (typeof result === "object" && result !== null && "ok" in result) {
    if (result.ok === true) return { ok: true };
    if ("error" in result && typeof result.error === "string" && result.error !== "") {
      return { ok: false, error: result.error };
    }
  }
  return { ok: false, error: "The desktop app could not add the host" };
}

/**
 * The `reorder` invoker is additive to the `servers` group (shells older
 * than the host-switcher's drag/⌥↑⌥↓ reorder expose only list/switch/add),
 * so it is narrowed separately from `isServersBridge` — the group stays
 * usable without it.
 */
function isServersReorderBridge(
  bridge: ShellServersBridge,
): bridge is ShellServersReorderBridge {
  return "reorder" in bridge && typeof Reflect.get(bridge, "reorder") === "function";
}

/** True when the shell can reorder its host list (`servers.reorder` present). */
export function canReorderShellHosts(): boolean {
  const bridge = serversBridge();
  return bridge !== null && isServersReorderBridge(bridge);
}

/**
 * Move a host to `toIndex` in the shell's host list — the switcher menu's
 * order IS the ⌥⌘1–9/Alt+1–9 accelerator map, so the shell rebuilds its
 * native menu on commit. Resolves `false` in a plain browser, on an older
 * shell whose `servers` group lacks the `reorder` invoker, or when the shell
 * rejects/denies the call. Never throws.
 */
export async function reorderShellHosts(id: string, toIndex: number): Promise<boolean> {
  const bridge = serversBridge();
  if (!bridge || !isServersReorderBridge(bridge)) return false;
  let result: unknown;
  try {
    result = await bridge.reorder(id, toIndex);
  } catch {
    return false;
  }
  return (
    typeof result === "object" && result !== null && "ok" in result && result.ok === true
  );
}

/** A `servers` group that also carries the optional `remove` invoker (newer shells). */
interface ShellServersRemoveBridge extends ShellServersBridge {
  remove: (id: string) => Promise<unknown>;
}

/** A `servers` group that also carries the optional `setUrl` invoker
 *  (shells newer than the Edit Host dialog's URL field). */
interface ShellServersSetUrlBridge extends ShellServersBridge {
  setUrl: (id: string, url: string) => Promise<unknown>;
}

/**
 * `setUrl` is additive like its siblings: the Edit Host dialog enables its
 * URL field only when the shell carries the invoker, so an older shell edits
 * names but never silently drops a URL change.
 */
function isServersSetUrlBridge(
  bridge: ShellServersBridge,
): bridge is ShellServersSetUrlBridge {
  return "setUrl" in bridge && typeof Reflect.get(bridge, "setUrl") === "function";
}

/** True when the shell can re-point a host at a new URL (`servers.setUrl` present). */
export function canSetShellHostUrl(): boolean {
  const bridge = serversBridge();
  return bridge !== null && isServersSetUrlBridge(bridge);
}

/**
 * Re-point a registered host at a new origin (the shell normalizes and
 * validates the URL, drops the old-origin lastPath, and reloads the host's
 * view). Resolves `false` in a plain browser, on a shell without the
 * `setUrl` invoker, on an invalid URL, or on a rejected/denied call.
 * Never throws.
 */
export async function setShellHostUrl(id: string, url: string): Promise<boolean> {
  const bridge = serversBridge();
  if (!bridge || !isServersSetUrlBridge(bridge)) return false;
  let result: unknown;
  try {
    result = await bridge.setUrl(id, url);
  } catch {
    return false;
  }
  return (
    typeof result === "object" && result !== null && "ok" in result && result.ok === true
  );
}

/** A `servers` group that also carries the optional `rename` invoker (newer shells). */
interface ShellServersRenameBridge extends ShellServersBridge {
  rename: (id: string, name: string) => Promise<unknown>;
}

/**
 * The `remove` invoker is additive to the `servers` group (shells older than
 * the host-switcher's per-row Disconnect expose only list/switch/add/reorder),
 * so it is narrowed separately from `isServersBridge` — the group stays
 * usable without it.
 */
function isServersRemoveBridge(
  bridge: ShellServersBridge,
): bridge is ShellServersRemoveBridge {
  return "remove" in bridge && typeof Reflect.get(bridge, "remove") === "function";
}

/** True when the shell can disconnect a registered host (`servers.remove` present). */
export function canRemoveShellHost(): boolean {
  const bridge = serversBridge();
  return bridge !== null && isServersRemoveBridge(bridge);
}

/**
 * Disconnect a registered host — the shell runs its native Cancel-default
 * confirm dialog and, on confirm, removes the registration and destroys the
 * host's view (an active host falls back to the first remaining or welcome).
 * The SPA adds no second confirmation; cancel resolves `true` as a successful
 * no-op. Resolves `false` in a plain browser, on an older shell whose
 * `servers` group lacks the `remove` invoker, or when the shell
 * rejects/denies the call. Never throws.
 */
export async function removeShellHost(id: string): Promise<boolean> {
  const bridge = serversBridge();
  if (!bridge || !isServersRemoveBridge(bridge)) return false;
  let result: unknown;
  try {
    result = await bridge.remove(id);
  } catch {
    return false;
  }
  return (
    typeof result === "object" && result !== null && "ok" in result && result.ok === true
  );
}

/** A `servers` group that also carries the optional `removeConfirmed` invoker
 *  (shells newer than the SPA-drawn disconnect confirm). */
interface ShellServersRemoveConfirmedBridge extends ShellServersBridge {
  removeConfirmed: (id: string) => Promise<unknown>;
}

/**
 * `removeConfirmed` is additive on top of `remove`: `servers:remove` shipped
 * with shell-side native confirmation and its meaning is frozen, so the
 * already-confirmed variant is a separate invoker. The SPA confirms with its
 * own themed dialog only when this one is present, and falls back to the
 * native-confirm `remove` path on shells that predate it — both skew
 * directions keep exactly one confirmation.
 */
function isServersRemoveConfirmedBridge(
  bridge: ShellServersBridge,
): bridge is ShellServersRemoveConfirmedBridge {
  return (
    "removeConfirmed" in bridge &&
    typeof Reflect.get(bridge, "removeConfirmed") === "function"
  );
}

/** True when the shell accepts an already-confirmed disconnect
 *  (`servers.removeConfirmed` present) — the gate for the SPA's own dialog. */
export function canConfirmedRemoveShellHost(): boolean {
  const bridge = serversBridge();
  return bridge !== null && isServersRemoveConfirmedBridge(bridge);
}

/**
 * Disconnect a registered host the SPA has ALREADY confirmed (its themed
 * dialog) — the shell shows no dialog and removes immediately. Resolves
 * `false` in a plain browser, on a shell whose `servers` group lacks the
 * `removeConfirmed` invoker, or when the shell rejects/denies the call.
 * Never throws.
 */
export async function confirmedRemoveShellHost(id: string): Promise<boolean> {
  const bridge = serversBridge();
  if (!bridge || !isServersRemoveConfirmedBridge(bridge)) return false;
  let result: unknown;
  try {
    result = await bridge.removeConfirmed(id);
  } catch {
    return false;
  }
  return (
    typeof result === "object" && result !== null && "ok" in result && result.ok === true
  );
}

/**
 * The `rename` invoker is additive to the `servers` group (shells older than
 * the host-switcher's inline row rename lack it), so it is narrowed
 * separately from `isServersBridge` — the group stays usable without it.
 */
function isServersRenameBridge(
  bridge: ShellServersBridge,
): bridge is ShellServersRenameBridge {
  return "rename" in bridge && typeof Reflect.get(bridge, "rename") === "function";
}

/** True when the shell can rename a registered host (`servers.rename` present). */
export function canRenameShellHost(): boolean {
  const bridge = serversBridge();
  return bridge !== null && isServersRenameBridge(bridge);
}

/**
 * Rename a registered host — names are display-only (entries key on the
 * immutable id) and appear in the shell's native menu, which the shell
 * rebuilds on commit. Resolves `false` in a plain browser, on an older shell
 * whose `servers` group lacks the `rename` invoker, or when the shell
 * rejects/denies the call. Never throws.
 */
export async function renameShellHost(id: string, name: string): Promise<boolean> {
  const bridge = serversBridge();
  if (!bridge || !isServersRenameBridge(bridge)) return false;
  let result: unknown;
  try {
    result = await bridge.rename(id, name);
  } catch {
    return false;
  }
  return (
    typeof result === "object" && result !== null && "ok" in result && result.ok === true
  );
}
/** The bridge's `windows` group — the multi-window bridge invokers. `close`
 *  is additive on top of `newWindow` (shells older than the ⇧⌘W binding
 *  expose only `newWindow`), so it is narrowed separately. */
interface ShellWindowsBridge {
  newWindow: () => Promise<unknown>;
}

interface ShellWindowsCloseBridge extends ShellWindowsBridge {
  close: () => Promise<unknown>;
}

function isWindowsBridge(value: unknown): value is ShellWindowsBridge {
  if (typeof value !== "object" || value === null) return false;
  if (!("newWindow" in value)) return false;
  return typeof value.newWindow === "function";
}

function isWindowsCloseBridge(bridge: ShellWindowsBridge): bridge is ShellWindowsCloseBridge {
  return "close" in bridge && typeof Reflect.get(bridge, "close") === "function";
}

/** The `windows` group when the bridge carries one — absent on older shells. */
function windowsBridge(): ShellWindowsBridge | null {
  const candidate = typeof window === "undefined" ? undefined : window.gridShell;
  if (typeof candidate !== "object" || candidate === null) return null;
  if (!("windows" in candidate)) return null;
  return isWindowsBridge(candidate.windows) ? candidate.windows : null;
}

/** True when the shell can open a new app window (`windows.newWindow` present). */
export function canNewShellWindow(): boolean {
  return windowsBridge() !== null;
}

/** True when the shell can close its own window (`windows.close` present). */
export function canCloseShellWindow(): boolean {
  const bridge = windowsBridge();
  return bridge !== null && isWindowsCloseBridge(bridge);
}

/**
 * Ask the shell to open a new app window — a duplicate of the current one
 * (same host, same route, fresh independent view; `shell:new-window`).
 * Resolves `false` in a plain browser, on an older shell without the
 * `windows` group, or when the shell rejects/denies the call. Never throws.
 */
export async function newShellWindow(): Promise<boolean> {
  const bridge = windowsBridge();
  if (!bridge) return false;
  let result: unknown;
  try {
    result = await bridge.newWindow();
  } catch {
    return false;
  }
  return (
    typeof result === "object" && result !== null && "ok" in result && result.ok === true
  );
}

/**
 * Ask the shell to close the app window this SPA is displayed in
 * (`shell:close-window` — the SENDER's window, not the focused one; closing
 * the last window quits nothing — window lifecycle is the shell's).
 * Resolves `false` in a plain browser, on an older shell whose `windows`
 * group lacks the `close` invoker, or when the shell rejects/denies the
 * call. Never throws.
 */
export async function closeShellWindow(): Promise<boolean> {
  const bridge = windowsBridge();
  if (!bridge || !isWindowsCloseBridge(bridge)) return false;
  let result: unknown;
  try {
    result = await bridge.close();
  } catch {
    return false;
  }
  return (
    typeof result === "object" && result !== null && "ok" in result && result.ok === true
  );
}

export function activeBundledHostId(): string | undefined {
  const conn = getActiveHostConnection();
  return conn.mode === "bundled" && conn.hostId ? conn.hostId : undefined;
}

/** The `badge` group — thin IPC invoker resolving unknown shapes. */
interface ShellBadgeBridge {
  set: (count: number, hostId?: string) => Promise<unknown>;
}

function isBadgeBridge(value: unknown): value is ShellBadgeBridge {
  if (typeof value !== "object" || value === null) return false;
  if (!("set" in value)) return false;
  return typeof value.set === "function";
}

/** The `badge` group when the bridge carries one — absent on older shells. */
function badgeBridge(): ShellBadgeBridge | null {
  const candidate = typeof window === "undefined" ? undefined : window.gridShell;
  if (typeof candidate !== "object" || candidate === null) return null;
  if (!("badge" in candidate)) return null;
  return isBadgeBridge(candidate.badge) ? candidate.badge : null;
}

/**
 * Report the waiting-agent count to the shell's dock/taskbar badge (`0`
 * clears). Resolves `false` in a plain browser, on an older shell without the
 * `badge` group, or when the shell rejects/denies the call. Never throws.
 */
export async function setShellBadge(count: number): Promise<boolean> {
  const bridge = badgeBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  let result: unknown;
  try {
    result = await (hostId ? bridge.set(count, hostId) : bridge.set(count));
  } catch {
    return false;
  }
  return (
    typeof result === "object" && result !== null && "ok" in result && result.ok === true
  );
}

/** The bridge's `accent` group — thin IPC invoker resolving unknown shapes. */
interface ShellAccentBridge {
  set: (hex: string, hostId?: string) => Promise<unknown>;
}

function isAccentBridge(value: unknown): value is ShellAccentBridge {
  if (typeof value !== "object" || value === null) return false;
  if (!("set" in value)) return false;
  return typeof value.set === "function";
}

/** The `accent` group when the bridge carries one — absent on older shells. */
function accentBridge(): ShellAccentBridge | null {
  const candidate = typeof window === "undefined" ? undefined : window.gridShell;
  if (typeof candidate !== "object" || candidate === null) return null;
  if (!("accent" in candidate)) return null;
  return isAccentBridge(candidate.accent) ? candidate.accent : null;
}

/**
 * Report the instance's fixed host-cell hex for the shell to persist per
 * host — the host-switcher's edge
 * bars read it; the theme-color meta carries only a 35% titlebar blend.
 * Resolves `false` in a plain browser, on an older shell without the
 * `accent` group, or when the shell rejects/denies the call. Never throws.
 */
export async function setShellAccent(hex: string): Promise<boolean> {
  const bridge = accentBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  let result: unknown;
  try {
    result = await (hostId ? bridge.set(hex, hostId) : bridge.set(hex));
  } catch {
    return false;
  }
  return (
    typeof result === "object" && result !== null && "ok" in result && result.ok === true
  );
}

// ── Strip subscriptions, nameplate report, app prefs ─────────────────────────
// Every member below is additive and optional (the optional-invoker pattern):
// structural narrowing, `false`/`null`/no-op disposer on absence, rejection or
// a malformed payload — never a throw.

/** Narrow a bridge group member to a function without asserting. */
function bridgeGroup(name: string): Record<string, unknown> | null {
  const candidate = typeof window === "undefined" ? undefined : window.gridShell;
  if (typeof candidate !== "object" || candidate === null || !(name in candidate)) return null;
  const group: unknown = Reflect.get(candidate, name);
  if (typeof group !== "object" || group === null) return null;
  return Object.fromEntries(Object.entries(group));
}

/** Register a bridge listener and report whether it returned a usable disposer. */
function trySubscribe(
  groupName: string,
  member: string,
  listener: (payload: unknown) => void,
): (() => void) | null {
  const group = bridgeGroup(groupName);
  const on = group?.[member];
  if (typeof on !== "function") return null;
  let dispose: unknown;
  try {
    dispose = on(listener);
  } catch {
    return null;
  }
  if (typeof dispose !== "function") return null;
  return () => {
    try {
      dispose();
    } catch {
      // A failed teardown leaves nothing the page can act on.
    }
  };
}

/** Shared bridge subscribers can always call the returned disposer. */
function subscribe(
  groupName: string,
  member: string,
  listener: (payload: unknown) => void,
): () => void {
  return trySubscribe(groupName, member, listener) ?? (() => {});
}

/** True when the shell pushes `servers:changed` (the strip then skips its
 *  focus/mount refetch fallbacks). */
export function canSubscribeShellServers(): boolean {
  return typeof bridgeGroup("servers")?.onChanged === "function";
}

/** Subscribe to host-list projection changes. Returns the unsubscribe. */
export function onShellServersChanged(handler: () => void): () => void {
  return subscribe("servers", "onChanged", () => handler());
}

/** Subscribe to "this view was just attached over another host" — the
 *  previous host's id, when the payload is well-formed. Returns the unsubscribe. */
export function onShellAttached(handler: (previousId: string) => void): () => void {
  return subscribe("servers", "onAttached", (payload) => {
    if (typeof payload !== "object" || payload === null || !("previousId" in payload)) return;
    if (typeof payload.previousId === "string") handler(payload.previousId);
  });
}

/** What a host's SPA reports for the strip's hover preview of it. */
export interface ShellNameplateReport {
  machine?: string;
  os?: string;
  agents?: number;
}

/** Report this host's nameplate fields to the shell. Resolves `false` in a
 *  browser, on a shell without the `nameplate` group, or on rejection. */
export async function setShellNameplate(report: ShellNameplateReport): Promise<boolean> {
  const set = bridgeGroup("nameplate")?.set;
  if (typeof set !== "function") return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? set({ ...report, hostId }) : set(report)));
  } catch {
    return false;
  }
}

/** Report this host's live canonical URL (`""` to clear) to the shell.
 *  Resolves `false` in a browser, on an older shell without `canonicalUrl`,
 *  or on rejection/non-ok. Never throws. */
export async function setShellCanonicalUrl(url: string): Promise<boolean> {
  const set = bridgeGroup("canonicalUrl")?.set;
  if (typeof set !== "function") return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? set(url, hostId) : set(url)));
  } catch {
    return false;
  }
}

export interface ShellHostIdentityPayload {
  displayName: string;
  hasInstanceName?: boolean;
}

/** Report this host's resolved display name (`instance_name` or short OS
 *  hostname) to Desktop Shell for live `hosts.yaml` + `hosts.json` sync.
 *  Resolves `false` in a browser, on an older shell without `hostIdentity`,
 *  or on rejection/non-ok. Never throws. */
export async function setShellHostIdentity(payload: ShellHostIdentityPayload): Promise<boolean> {
  const set = bridgeGroup("hostIdentity")?.set;
  if (typeof set !== "function") return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? set({ ...payload, hostId }) : set(payload)));
  } catch {
    return false;
  }
}

/** Pre-register an expected `https://*.ts.net` origin with Desktop Shell
 *  before calling `POST /api/tailscale/rename` so the shell can poll the
 *  new origin, migrate `hosts.yaml` + `hosts.json`, and reload open views.
 *  Resolves `false` in a browser, on an older shell without `tailscale`,
 *  or on rejection/non-ok. Never throws. */
export async function expectShellTailscaleRename(expectedOrigin: string): Promise<boolean> {
  const expectRename = bridgeGroup("tailscale")?.expectRename;
  if (typeof expectRename !== "function") return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? expectRename(expectedOrigin, hostId) : expectRename(expectedOrigin)));
  } catch {
    return false;
  }
}

interface ShellHostsBridge {
  list: () => Promise<unknown>;
  add: (payload: { url: string; name?: string; switchToHost?: boolean }) => Promise<unknown>;
  remove: (id: string) => Promise<unknown>;
  switch: (id: string) => Promise<unknown>;
  probe: (url: string) => Promise<unknown>;
  check: (ids?: string[]) => Promise<unknown>;
}

function isHostsBridge(value: unknown): value is ShellHostsBridge {
  if (typeof value !== "object" || value === null) return false;
  return (
    "list" in value &&
    typeof value.list === "function" &&
    "add" in value &&
    typeof value.add === "function" &&
    "remove" in value &&
    typeof value.remove === "function" &&
    "switch" in value &&
    typeof value.switch === "function" &&
    "probe" in value &&
    typeof value.probe === "function" &&
    "check" in value &&
    typeof value.check === "function"
  );
}

function hostsBridge(): ShellHostsBridge | null {
  const candidate = typeof window === "undefined" ? undefined : window.gridShell;
  if (typeof candidate !== "object" || candidate === null) return null;
  if (!("hosts" in candidate)) return null;
  return isHostsBridge(candidate.hosts) ? candidate.hosts : null;
}

/** True when the shell exposes the `hosts.yaml`-aligned `gridShell.hosts` group. */
export function canUseShellHosts(): boolean {
  return hostsBridge() !== null;
}

function isHostsListOk(value: unknown): value is { ok: true; hosts: ShellServer[] } {
  if (typeof value !== "object" || value === null) return false;
  if (!("ok" in value) || value.ok !== true) return false;
  if (!("hosts" in value)) return false;
  return Array.isArray(value.hosts) && value.hosts.every(isShellServer);
}

export interface ShellHostsListEnvelope {
  hosts: ShellServer[];
  retiredSshHosts: RetiredSshHostNotice[];
  legacyReviews: string[];
  yamlError?: string;
}

function isRetiredSshNotice(value: unknown): value is RetiredSshHostNotice {
  if (typeof value !== "object" || value === null) return false;
  const obj = value as Record<string, unknown>;
  return (
    typeof obj.name === "string" &&
    typeof obj.target === "string" &&
    (obj.suggestedUrl === undefined || typeof obj.suggestedUrl === "string")
  );
}

/** Read the shell's unified host list plus retired SSH / registry metadata. */
export async function listShellHostsEnvelope(): Promise<ShellHostsListEnvelope | null> {
  const bridge = hostsBridge();
  if (!bridge) return null;
  let result: unknown;
  try {
    result = await bridge.list();
  } catch {
    return null;
  }
  if (!isHostsListOk(result)) return null;
  const rec = result as Record<string, unknown>;
  const retiredSshHosts = Array.isArray(rec.retiredSshHosts)
    ? rec.retiredSshHosts.filter(isRetiredSshNotice)
    : [];
  const legacyReviews = Array.isArray(rec.legacyReviews)
    ? rec.legacyReviews.filter((r): r is string => typeof r === "string")
    : [];
  const yamlError = typeof rec.yamlError === "string" && rec.yamlError !== "" ? rec.yamlError : undefined;
  return {
    hosts: result.hosts,
    retiredSshHosts,
    legacyReviews,
    ...(yamlError ? { yamlError } : {}),
  };
}

/** Read the shell's unified host list (`hosts.list`), or `null` on absence/failure. */
export async function listShellHosts(): Promise<ShellServer[] | null> {
  const env = await listShellHostsEnvelope();
  return env ? env.hosts : null;
}

/** Confirm replacement of a mismatched host_id (`hosts:replace-identity`). */
export async function replaceShellHostIdentity(
  id: string,
): Promise<{ ok: true; host: ShellServer | null } | { ok: false; error: string }> {
  const fn = bridgeGroup("hosts")?.replaceIdentity;
  if (typeof fn !== "function") {
    return { ok: false, error: "This desktop app does not support identity replacement" };
  }
  try {
    const raw: unknown = await fn(id);
    if (typeof raw === "object" && raw !== null && "ok" in raw) {
      if (raw.ok === true) {
        const host = "host" in raw && isShellServer(raw.host) ? raw.host : null;
        return { ok: true, host };
      }
      if ("error" in raw && typeof raw.error === "string" && raw.error !== "") {
        return { ok: false, error: raw.error };
      }
    }
  } catch {
    return { ok: false, error: "The desktop app did not answer" };
  }
  return { ok: false, error: "Could not replace host identity" };
}

/** Dismiss one (or all, when `target` is omitted) retired SSH host notice. */
export async function dismissShellRetiredSshHost(target?: string): Promise<boolean> {
  const fn = bridgeGroup("hosts")?.dismissRetiredSsh;
  if (typeof fn !== "function") return false;
  try {
    return isOkResult(await fn(target));
  } catch {
    return false;
  }
}

export type AddShellHostEntryResult =
  | { ok: true; host: ShellServer | null; warning?: string }
  | { ok: false; error: string };

/** Add a host via `gridShell.hosts.add` (default non-switching, offline-with-name supported). */
export async function addShellHostEntry(input: {
  url: string;
  name?: string;
  switchToHost?: boolean;
}): Promise<AddShellHostEntryResult> {
  const bridge = hostsBridge();
  if (!bridge) {
    return { ok: false, error: "This desktop app does not support hosts.add" };
  }
  let result: unknown;
  try {
    result = await bridge.add(input);
  } catch {
    return { ok: false, error: "The desktop app did not answer" };
  }
  if (typeof result === "object" && result !== null && "ok" in result) {
    if (result.ok === true) {
      const host = "host" in result && isShellServer(result.host) ? result.host : null;
      const warning =
        "warning" in result && typeof result.warning === "string" && result.warning !== ""
          ? result.warning
          : undefined;
      return warning !== undefined ? { ok: true, host, warning } : { ok: true, host };
    }
    if ("error" in result && typeof result.error === "string" && result.error !== "") {
      return { ok: false, error: result.error };
    }
  }
  return { ok: false, error: "The desktop app could not add the host" };
}

/** Remove a host via `gridShell.hosts.remove` (updates `hosts.yaml` and `hosts.json`). */
export async function removeShellHostEntry(id: string): Promise<boolean> {
  const bridge = hostsBridge();
  if (!bridge) return false;
  try {
    return isOkResult(await bridge.remove(id));
  } catch {
    return false;
  }
}

/** Switch to a host via `gridShell.hosts.switch`. */
export async function switchShellHostEntry(id: string): Promise<boolean> {
  const bridge = hostsBridge();
  if (!bridge) return false;
  try {
    return isOkResult(await bridge.switch(id));
  } catch {
    return false;
  }
}

/** True when the shell exposes additive `gridShell.hosts.configure`. */
export function canConfigureShellHost(): boolean {
  return typeof bridgeGroup("hosts")?.configure === "function";
}

/** Switch to a host and open Settings -> Remote (`gridShell.hosts.configure`). */
export async function configureShellHost(id: string): Promise<boolean> {
  const fn = bridgeGroup("hosts")?.configure;
  if (typeof fn !== "function") return false;
  try {
    return isOkResult(await fn(id));
  } catch {
    return false;
  }
}

/** Subscribe to `gridShell.hosts.onOpenSettings` (validating payload `{ tab }`). */
export function onShellOpenSettings(handler: (tab: SettingsTab) => void): () => void {
  return subscribe("hosts", "onOpenSettings", (payload) => {
    if (typeof payload !== "object" || payload === null || !("tab" in payload)) return;
    if (typeof payload.tab === "string") {
      const tab = parseSettingsTab(payload.tab);
      if (tab) handler(tab);
    }
  });
}

/** True when the shell exposes additive `gridShell.hosts.openPath`. */
export function canOpenShellHostPath(): boolean {
  return typeof bridgeGroup("hosts")?.openPath === "function";
}

/** Switch to a host and navigate to a relative SPA path via `gridShell.hosts.openPath`. */
export async function openShellHostPath(hostId: string, path: string): Promise<boolean> {
  const fn = bridgeGroup("hosts")?.openPath;
  if (typeof fn !== "function") return false;
  try {
    return isOkResult(await fn(hostId, path));
  } catch {
    return false;
  }
}

/** Subscribe to `gridShell.hosts.onNavigate` (validating relative `{ path }`). */
export function onShellNavigate(handler: (path: string) => void): () => void {
  return subscribe("hosts", "onNavigate", (payload) => {
    if (typeof payload !== "object" || payload === null || !("path" in payload)) return;
    if (
      typeof payload.path === "string" &&
      payload.path.startsWith("/") &&
      !payload.path.startsWith("//") &&
      !/[\s\x00-\x1f\x7f]/.test(payload.path)
    ) {
      handler(payload.path);
    }
  });
}

export interface DeepLinkErrorPayload {
  reason: "invalid_url" | "unregistered_origin" | "unrelated_route";
  message: string;
  origin: string | null;
  rawUrl: string;
}

function isDeepLinkErrorReason(
  value: unknown,
): value is DeepLinkErrorPayload["reason"] {
  return (
    value === "invalid_url" ||
    value === "unregistered_origin" ||
    value === "unrelated_route"
  );
}

/** Subscribe to `gridShell.deeplink.onError` (main-process deep-link rejection diagnostics). */
export function onShellDeepLinkError(
  handler: (payload: DeepLinkErrorPayload) => void,
): () => void {
  return subscribe("deeplink", "onError", (payload) => {
    if (typeof payload !== "object" || payload === null) return;
    const reason = Reflect.get(payload, "reason");
    const message = Reflect.get(payload, "message");
    const rawOrigin = Reflect.get(payload, "origin");
    const rawUrlValue = Reflect.get(payload, "rawUrl");
    if (!isDeepLinkErrorReason(reason)) return;
    if (typeof message !== "string" || message === "") return;
    const origin = typeof rawOrigin === "string" ? rawOrigin : null;
    const rawUrl = typeof rawUrlValue === "string" ? rawUrlValue : "";
    handler({
      reason,
      message,
      origin,
      rawUrl,
    });
  });
}

export type OpenShellDeepLinkResult =
  | {
      ok: true;
      kind: "canonical_tab" | "spa_route";
      hostId: string;
      route: string;
      tabId?: string;
      origin?: string;
    }
  | {
      ok: false;
      reason: "invalid_url" | "unregistered_origin" | "unrelated_route";
      origin?: string;
      message: string;
    };

/** True when the desktop shell exposes `gridShell.deeplink.open` (paste-to-open). */
export function canOpenShellDeepLink(): boolean {
  return typeof bridgeGroup("deeplink")?.open === "function";
}

/** Resolve and open a pasted canonical HTTPS Tab link or `grid://` URL in Electron. */
export async function openShellDeepLink(rawUrl: string): Promise<OpenShellDeepLinkResult> {
  const fn = bridgeGroup("deeplink")?.open;
  if (typeof fn !== "function") {
    return {
      ok: false,
      reason: "invalid_url",
      message: "Open link in Grid is unavailable in this shell",
    };
  }
  let res: unknown;
  try {
    res = await fn(rawUrl);
  } catch {
    return {
      ok: false,
      reason: "invalid_url",
      message: "The desktop app did not respond",
    };
  }
  if (typeof res === "object" && res !== null && "ok" in res) {
    if (
      res.ok === true &&
      typeof Reflect.get(res, "hostId") === "string" &&
      typeof Reflect.get(res, "route") === "string"
    ) {
      const kind = Reflect.get(res, "kind") === "canonical_tab" ? "canonical_tab" : "spa_route";
      const tabId = Reflect.get(res, "tabId");
      const origin = Reflect.get(res, "origin");
      return {
        ok: true,
        kind,
        hostId: Reflect.get(res, "hostId") as string,
        route: Reflect.get(res, "route") as string,
        ...(typeof tabId === "string" ? { tabId } : {}),
        ...(typeof origin === "string" ? { origin } : {}),
      };
    }
    const reason = Reflect.get(res, "reason");
    const message = Reflect.get(res, "message");
    const origin = Reflect.get(res, "origin");
    return {
      ok: false,
      reason: isDeepLinkErrorReason(reason) ? reason : "invalid_url",
      ...(typeof origin === "string" ? { origin } : {}),
      message: typeof message === "string" && message !== "" ? message : "Could not open Grid link",
    };
  }
  return {
    ok: false,
    reason: "invalid_url",
    message: "Invalid response opening Grid link",
  };
}

/** Subscribe to `gridShell.deeplink.onPromptOpen` (Hosts → Open Link in Grid… menu action). */
export function onShellDeepLinkPromptOpen(handler: () => void): () => void {
  return subscribe("deeplink", "onPromptOpen", () => handler());
}

export type PrefetchShellHostWorkspaceResult =
  | { ok: true; workspaceData: unknown; latencyMs: number }
  | { ok: false; status: number; errorCode?: string; certError?: boolean; error: string };

/** True when the shell exposes `gridShell.hosts.prefetch` for isolated background prefetch. */
export function canPrefetchShellHostWorkspace(): boolean {
  return typeof bridgeGroup("hosts")?.prefetch === "function";
}

/**
 * Prefetch a non-active registered host's `/api/grid/workspace` through that
 * host's own isolated Electron session (`persist:grid-host:<hostId>`) so
 * tailnet routing, TLS, cookies, and host-scoped auth stay strictly isolated.
 */
export async function prefetchShellHostWorkspace(
  hostId: string,
): Promise<PrefetchShellHostWorkspaceResult> {
  const fn = bridgeGroup("hosts")?.prefetch;
  if (typeof fn !== "function") {
    return { ok: false, status: 0, error: "Host prefetch is unavailable in this shell" };
  }
  let res: unknown;
  try {
    res = await fn(hostId);
  } catch {
    return { ok: false, status: 0, error: "The desktop app did not answer" };
  }
  if (typeof res === "object" && res !== null && "ok" in res) {
    if (res.ok === true && "workspaceData" in res) {
      const latency = Reflect.get(res, "latencyMs");
      return {
        ok: true,
        workspaceData: Reflect.get(res, "workspaceData"),
        latencyMs: typeof latency === "number" && Number.isFinite(latency) ? latency : 1,
      };
    }
    const status = Reflect.get(res, "status");
    const errorCode = Reflect.get(res, "errorCode");
    const certError = Reflect.get(res, "certError");
    const error = Reflect.get(res, "error");
    return {
      ok: false,
      status: typeof status === "number" ? status : 0,
      ...(typeof errorCode === "string" ? { errorCode } : {}),
      ...(certError === true ? { certError: true } : {}),
      error: typeof error === "string" && error !== "" ? error : "Prefetch failed",
    };
  }
  return { ok: false, status: 0, error: "Invalid prefetch response" };
}

export interface CreateShellHostPageInput {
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
}

export type CreateShellHostPageResult =
  | {
      ok: true;
      page: unknown;
      tab: unknown;
      workspace: unknown;
      selection?: unknown;
      switched: boolean;
    }
  | {
      ok: false;
      status: number;
      errorCode?: string;
      certError?: boolean;
      currentRev?: number;
      error: string;
    };

/** True when the shell exposes `gridShell.hosts.createPage` for isolated target-host page creation. */
export function canCreateShellHostPage(): boolean {
  return typeof bridgeGroup("hosts")?.createPage === "function";
}

/**
 * Create a new solo terminal Page on a registered target host through that
 * host's own isolated Electron session (`persist:grid-host:<hostId>`) and,
 * when `select !== false`, switch the window to the target host focused on
 * the newly created Tab.
 */
export async function createShellHostPage(
  hostId: string,
  input: CreateShellHostPageInput,
): Promise<CreateShellHostPageResult> {
  const fn = bridgeGroup("hosts")?.createPage;
  if (typeof fn !== "function") {
    return { ok: false, status: 0, error: "Host page creation is unavailable in this shell" };
  }
  let res: unknown;
  try {
    res = await fn({
      hostId,
      ...(input.title !== undefined ? { title: input.title } : {}),
      ...(input.select !== undefined ? { select: input.select } : {}),
      tab: input.tab,
    });
  } catch {
    return { ok: false, status: 0, error: "The desktop app did not answer" };
  }
  if (typeof res === "object" && res !== null && "ok" in res) {
    if (res.ok === true && "page" in res && "tab" in res && "workspace" in res) {
      return {
        ok: true,
        page: Reflect.get(res, "page"),
        tab: Reflect.get(res, "tab"),
        workspace: Reflect.get(res, "workspace"),
        ...("selection" in res ? { selection: Reflect.get(res, "selection") } : {}),
        switched: Reflect.get(res, "switched") === true,
      };
    }
    const status = Reflect.get(res, "status");
    const errorCode = Reflect.get(res, "errorCode");
    const certError = Reflect.get(res, "certError");
    const currentRev = Reflect.get(res, "currentRev");
    const error = Reflect.get(res, "error");
    return {
      ok: false,
      status: typeof status === "number" ? status : 0,
      ...(typeof errorCode === "string" ? { errorCode } : {}),
      ...(certError === true ? { certError: true } : {}),
      ...(typeof currentRev === "number" && Number.isFinite(currentRev) ? { currentRev } : {}),
      error: typeof error === "string" && error !== "" ? error : "Could not create Page on host",
    };
  }
  return { ok: false, status: 0, error: "Invalid create-page response" };
}

// ─── Private tailnet transport & connection status (shared with SHL-234) ───

export type ShellLocalTransportPhase =
  | "ready"
  | "restarting"
  | "tailnet_disabled"
  | "tailnet_not_ready"
  | "unavailable";

export type ShellHostRouteKind = "tailnet" | "direct" | "loopback";

export type ShellHostTransportRouteStatus =
  | "connected"
  | "reconnecting"
  | "disconnected"
  | "local_unavailable"
  | "cert_error"
  | "auth_required"
  | "id_conflict";

export interface ShellHostTransportState {
  hostId: string;
  url: string;
  route: ShellHostRouteKind;
  status: ShellHostTransportRouteStatus;
  failureClass?: string;
  error?: string;
  lastConnectedAt?: number;
  lastErrorAt?: number;
  generation: number;
}

export interface ShellLocalTransportStatus {
  phase: ShellLocalTransportPhase;
  available: boolean;
  canReachHosts: boolean;
  canReceiveLinks: boolean;
  tailscaleState: string;
  error?: string;
  failureClass?: string;
  generation: number;
  daemonOrigin?: string;
  pid?: number;
  affectedHostCount: number;
  hosts: Record<string, ShellHostTransportState>;
}

export interface ShellTransportReconnectPayload {
  hostId: string;
  generation: number;
  reason: "local_restart" | "transport_restored" | "manual";
}

function isTransportPhase(value: unknown): value is ShellLocalTransportPhase {
  return (
    value === "ready" ||
    value === "restarting" ||
    value === "tailnet_disabled" ||
    value === "tailnet_not_ready" ||
    value === "unavailable"
  );
}

function isRouteKind(value: unknown): value is ShellHostRouteKind {
  return value === "tailnet" || value === "direct" || value === "loopback";
}

function isHostRouteStatus(value: unknown): value is ShellHostTransportRouteStatus {
  return (
    value === "connected" ||
    value === "reconnecting" ||
    value === "disconnected" ||
    value === "local_unavailable" ||
    value === "cert_error" ||
    value === "auth_required" ||
    value === "id_conflict"
  );
}

function narrowLocalTransportStatus(raw: unknown): ShellLocalTransportStatus | null {
  if (typeof raw !== "object" || raw === null) return null;
  const phase = Reflect.get(raw, "phase");
  if (!isTransportPhase(phase)) return null;
  const available = Reflect.get(raw, "available") === true;
  const canReachHosts = Reflect.get(raw, "canReachHosts") === true;
  const canReceiveLinks = Reflect.get(raw, "canReceiveLinks") === true;
  const tailscaleStateRaw = Reflect.get(raw, "tailscaleState");
  const tailscaleState = typeof tailscaleStateRaw === "string" ? tailscaleStateRaw : "unknown";
  const generationRaw = Reflect.get(raw, "generation");
  const generation = typeof generationRaw === "number" && Number.isFinite(generationRaw) ? generationRaw : 0;
  const affectedRaw = Reflect.get(raw, "affectedHostCount");
  const affectedHostCount =
    typeof affectedRaw === "number" && Number.isFinite(affectedRaw) ? affectedRaw : 0;

  const hostsRaw = Reflect.get(raw, "hosts");
  const hosts: Record<string, ShellHostTransportState> = {};
  if (typeof hostsRaw === "object" && hostsRaw !== null) {
    for (const [k, v] of Object.entries(hostsRaw)) {
      if (typeof v !== "object" || v === null) continue;
      const hostId = Reflect.get(v, "hostId");
      const url = Reflect.get(v, "url");
      const route = Reflect.get(v, "route");
      const status = Reflect.get(v, "status");
      if (
        typeof hostId !== "string" ||
        typeof url !== "string" ||
        !isRouteKind(route) ||
        !isHostRouteStatus(status)
      ) {
        continue;
      }
      const failureClass = Reflect.get(v, "failureClass");
      const error = Reflect.get(v, "error");
      const lastConnectedAt = Reflect.get(v, "lastConnectedAt");
      const lastErrorAt = Reflect.get(v, "lastErrorAt");
      const hostGen = Reflect.get(v, "generation");
      hosts[k] = {
        hostId,
        url,
        route,
        status,
        ...(typeof failureClass === "string" ? { failureClass } : {}),
        ...(typeof error === "string" ? { error } : {}),
        ...(typeof lastConnectedAt === "number" ? { lastConnectedAt } : {}),
        ...(typeof lastErrorAt === "number" ? { lastErrorAt } : {}),
        generation: typeof hostGen === "number" ? hostGen : 0,
      };
    }
  }

  const error = Reflect.get(raw, "error");
  const failureClass = Reflect.get(raw, "failureClass");
  const daemonOrigin = Reflect.get(raw, "daemonOrigin");
  const pid = Reflect.get(raw, "pid");

  return {
    phase,
    available,
    canReachHosts,
    canReceiveLinks,
    tailscaleState,
    ...(typeof error === "string" ? { error } : {}),
    ...(typeof failureClass === "string" ? { failureClass } : {}),
    generation,
    ...(typeof daemonOrigin === "string" ? { daemonOrigin } : {}),
    ...(typeof pid === "number" ? { pid } : {}),
    affectedHostCount,
    hosts,
  };
}

/** True when the desktop shell exposes `gridShell.transport` (SHL-230 / SHL-234 contract). */
export function canUseShellTransport(): boolean {
  return typeof bridgeGroup("transport")?.getStatus === "function";
}

/** Query the current non-secret local private tailnet transport & per-host route status. */
export async function getShellTransportStatus(): Promise<ShellLocalTransportStatus | null> {
  const fn = bridgeGroup("transport")?.getStatus;
  if (typeof fn !== "function") return null;
  try {
    return narrowLocalTransportStatus(await fn());
  } catch {
    return null;
  }
}

/** Force a re-check of local gridd's transport descriptor and reconnect tailnet hosts. */
export async function refreshShellTransport(): Promise<ShellLocalTransportStatus | null> {
  const fn = bridgeGroup("transport")?.refresh;
  if (typeof fn !== "function") return getShellTransportStatus();
  try {
    return narrowLocalTransportStatus(await fn());
  } catch {
    return null;
  }
}

/** Subscribe to `gridShell.transport.onStatusChanged` pushes from Electron main process. */
export function onShellTransportStatusChanged(
  handler: (status: ShellLocalTransportStatus) => void,
): () => void {
  return subscribe("transport", "onStatusChanged", (payload) => {
    const narrowed = narrowLocalTransportStatus(payload);
    if (narrowed) handler(narrowed);
  });
}

/** Subscribe to `gridShell.transport.onReconnect` pushes targeting this host view. */
export function onShellTransportReconnect(
  handler: (payload: ShellTransportReconnectPayload) => void,
): () => void {
  return subscribe("transport", "onReconnect", (payload) => {
    if (typeof payload !== "object" || payload === null) return;
    const hostId = Reflect.get(payload, "hostId");
    const generation = Reflect.get(payload, "generation");
    const reason = Reflect.get(payload, "reason");
    if (typeof hostId !== "string" || typeof generation !== "number") return;
    const normReason: ShellTransportReconnectPayload["reason"] =
      reason === "local_restart" || reason === "transport_restored" || reason === "manual"
        ? reason
        : "transport_restored";
    handler({ hostId, generation, reason: normReason });
  });
}

/** True when the shell exposes additive `gridShell.hosts.setUrl` (probe-gated in-place migration). */
export function canSetShellHostEntryUrl(): boolean {
  return typeof bridgeGroup("hosts")?.setUrl === "function";
}

export type SetShellHostEntryUrlResult =
  | { ok: true; url: string }
  | { ok: false; error: string };

/** Probe-gated in-place URL migration via `gridShell.hosts.setUrl`. */
export async function setShellHostEntryUrl(
  id: string,
  url: string,
): Promise<SetShellHostEntryUrlResult> {
  const fn = bridgeGroup("hosts")?.setUrl;
  if (typeof fn !== "function") {
    return { ok: false, error: "This desktop app does not support updating host URLs" };
  }
  let result: unknown;
  try {
    result = await fn(id, url);
  } catch {
    return { ok: false, error: "The desktop app did not answer" };
  }
  if (typeof result === "object" && result !== null && "ok" in result) {
    if (result.ok === true && "url" in result && typeof result.url === "string") {
      return { ok: true, url: result.url };
    }
    if ("error" in result && typeof result.error === "string" && result.error !== "") {
      return { ok: false, error: result.error };
    }
  }
  return { ok: false, error: "The desktop app could not update the host URL" };
}

function narrowProbeHealth(value: unknown): HealthResponse | null {
  if (typeof value !== "object" || value === null) return null;
  if (!("ok" in value) || value.ok !== true) return null;
  if (!("hostname" in value) || typeof value.hostname !== "string") return null;
  const out: HealthResponse = {
    status: "ok",
    hostname: value.hostname,
  };
  if ("instanceName" in value && typeof value.instanceName === "string") {
    out.instanceName = value.instanceName;
  }
  if ("canonicalUrl" in value && typeof value.canonicalUrl === "string") {
    out.canonicalUrl = value.canonicalUrl;
  }
  if ("instanceColor" in value && typeof value.instanceColor === "string") {
    out.instanceColor = value.instanceColor;
  }
  if ("version" in value && typeof value.version === "string") {
    out.version = value.version;
  }
  if ("os" in value && typeof value.os === "string") {
    out.os = value.os;
  }
  return out;
}

/** Probe a remote `/api/health` from main process (bypasses browser CORS/mixed-content). */
export async function probeShellHost(url: string): Promise<HealthResponse | null> {
  const bridge = hostsBridge();
  if (!bridge) return null;
  let result: unknown;
  try {
    result = await bridge.probe(url);
  } catch {
    return null;
  }
  return narrowProbeHealth(result);
}

export interface ShellHostCheckResult {
  id: string;
  name: string;
  url: string;
  reachable: boolean;
  hostId?: string;
  verified?: boolean;
  latencyMs?: number;
  version?: string;
  canonicalUrl?: string;
  instanceColor?: string;
  drift?: boolean;
  autoSwitched?: boolean;
  previousUrl?: string;
  idConflict?: HostIdConflictInfo;
  failureClass?: HostTransportFailureClass;
  error?: string;
}

const VALID_TRANSPORT_FAILURE_CLASSES = new Set<string>([
  "local_transport_unavailable",
  "local_tailnet_disabled",
  "local_tailnet_not_ready",
  "destination_not_approved",
  "remote_peer_unreachable",
  "tls_certificate_error",
  "unknown",
]);

function isHostTransportFailureClass(value: unknown): value is HostTransportFailureClass {
  return typeof value === "string" && VALID_TRANSPORT_FAILURE_CLASSES.has(value);
}

function isHostIdConflictInfo(value: unknown): value is HostIdConflictInfo {
  if (typeof value !== "object" || value === null) return false;
  const obj = value as Record<string, unknown>;
  return (
    typeof obj.url === "string" &&
    typeof obj.reportedHostId === "string" &&
    (obj.reason === "mismatch" || obj.reason === "duplicate" || obj.reason === "matches_local") &&
    (obj.expectedHostId === undefined || typeof obj.expectedHostId === "string")
  );
}

function isShellHostCheckResult(value: unknown): value is ShellHostCheckResult {
  if (typeof value !== "object" || value === null) return false;
  if (
    !("id" in value) ||
    typeof value.id !== "string" ||
    !("name" in value) ||
    typeof value.name !== "string" ||
    !("url" in value) ||
    typeof value.url !== "string" ||
    !("reachable" in value) ||
    typeof value.reachable !== "boolean"
  ) {
    return false;
  }
  return (
    (!("hostId" in value) || value.hostId === undefined || typeof value.hostId === "string") &&
    (!("verified" in value) || value.verified === undefined || typeof value.verified === "boolean") &&
    (!("latencyMs" in value) || value.latencyMs === undefined || typeof value.latencyMs === "number") &&
    (!("version" in value) || value.version === undefined || typeof value.version === "string") &&
    (!("canonicalUrl" in value) || value.canonicalUrl === undefined || typeof value.canonicalUrl === "string") &&
    (!("instanceColor" in value) || value.instanceColor === undefined || typeof value.instanceColor === "string") &&
    (!("drift" in value) || value.drift === undefined || typeof value.drift === "boolean") &&
    (!("autoSwitched" in value) || value.autoSwitched === undefined || typeof value.autoSwitched === "boolean") &&
    (!("previousUrl" in value) || value.previousUrl === undefined || typeof value.previousUrl === "string") &&
    (!("idConflict" in value) || value.idConflict === undefined || isHostIdConflictInfo(value.idConflict)) &&
    (!("failureClass" in value) || value.failureClass === undefined || isHostTransportFailureClass(value.failureClass)) &&
    (!("error" in value) || value.error === undefined || typeof value.error === "string")
  );
}

function isHostsCheckOk(value: unknown): value is { ok: true; results: ShellHostCheckResult[] } {
  if (typeof value !== "object" || value === null) return false;
  if (!("ok" in value) || value.ok !== true) return false;
  if (!("results" in value)) return false;
  return Array.isArray(value.results) && value.results.every(isShellHostCheckResult);
}

/** Check reachability and `canonicalUrl` drift for all or selected shell hosts. */
export async function checkShellHosts(ids?: string[]): Promise<ShellHostCheckResult[] | null> {
  const bridge = hostsBridge();
  if (!bridge) return null;
  let result: unknown;
  try {
    result = await bridge.check(ids);
  } catch {
    return null;
  }
  return isHostsCheckOk(result) ? result.results : null;
}

/** Subscribe to `gridShell.hosts.onChanged` (with no-op fallback outside capable shells). */
export function onShellHostsChanged(handler: () => void): () => void {
  return subscribe("hosts", "onChanged", () => handler());
}

/** True when the shell carries the app-prefs invokers (`prefs.get` + `set`). */
export function canUseShellPrefs(): boolean {
  const group = bridgeGroup("prefs");
  return typeof group?.get === "function" && typeof group?.set === "function";
}

async function getAppPrefs(): Promise<unknown> {
  const get = bridgeGroup("prefs")?.get;
  if (typeof get !== "function") return null;
  try {
    const result: unknown = await get();
    if (typeof result === "object" && result !== null && "ok" in result && result.ok === true && "prefs" in result) {
      return result.prefs;
    }
  } catch {
    // Unavailable while the shell is disconnecting.
  }
  return null;
}

export async function getShellStripPrefs(): Promise<StripPrefs | null> {
  return parseStripPrefs(await getAppPrefs());
}

export async function getShellZoomLevel(): Promise<number | undefined> {
  const prefs = await getAppPrefs();
  if (typeof prefs !== "object" || prefs === null || !("view" in prefs)) return;
  const view = prefs.view;
  if (typeof view !== "object" || view === null || !("zoomLevel" in view)) return;
  const level = view.zoomLevel;
  if (typeof level === "number" && Number.isFinite(level)) return level;
}

export function onShellZoomChange(handler: (level: number) => void): (() => void) | null {
  return trySubscribe("view", "onZoomChanged", (level) => {
    if (typeof level === "number" && Number.isFinite(level)) handler(level);
  });
}

/** True when the shell carries `view.change` — absent in a browser and in a
 *  desktop app older than the zoom stepper bridge. */
export function canChangeShellZoom(): boolean {
  return typeof bridgeGroup("view")?.change === "function";
}

/** Step the desktop app's zoom. Resolves `false` on absence, rejection or a
 *  non-ok reply; the new level arrives through `onShellZoomChange`. */
export async function changeShellZoom(step: AppZoomStep): Promise<boolean> {
  const change = bridgeGroup("view")?.change;
  if (typeof change !== "function") return false;
  try {
    return isOkResult(await change(step));
  } catch {
    return false;
  }
}

async function writeAppPref(key: string, value: unknown): Promise<boolean> {
  const set = bridgeGroup("prefs")?.set;
  if (typeof set !== "function") return false;
  try {
    return isOkResult(await set(key, value));
  } catch {
    return false;
  }
}

/** The strip pref keys the SPA may write, each narrowed to its value type
 *  (`strip.motion` also accepts the legacy `sweep` an older SPA's Settings
 *  still writes; the store keeps it raw). */
type ShellStripPrefValue = {
  "strip.effect": StripEffect;
  "strip.motion": StoredStripMotion;
  "strip.glint": boolean;
};

export function setShellPref<K extends keyof ShellStripPrefValue>(
  key: K,
  value: ShellStripPrefValue[K],
): Promise<boolean> {
  return writeAppPref(key, value);
}

export async function getShellViewerPrefs(): Promise<ViewerPrefs | null> {
  return parseViewerPrefs(await getAppPrefs());
}

export function setShellViewerPref<K extends ViewerPrefKey>(key: K, value: ViewerPrefValue<K>): Promise<boolean> {
  return writeAppPref(`viewer.${key}`, value);
}

/** Viewer prefs and the seed invoker shipped together. The get payload still
 * determines whether the app store is available. */
export function hasShellViewerSeed(): boolean {
  return typeof bridgeGroup("prefs")?.seed === "function";
}

export async function seedShellViewerPrefs(entries: ViewerPrefs): Promise<boolean> {
  const seed = bridgeGroup("prefs")?.seed;
  if (typeof seed !== "function") return false;
  try {
    return isOkResult(await seed(entries));
  } catch {
    return false;
  }
}

export function onShellViewerPrefsChange(handler: (prefs: ViewerPrefs) => void): () => void {
  return subscribe("prefs", "onChange", (payload) => {
    const prefs = parseViewerPrefs(payload);
    if (prefs) handler(prefs);
  });
}

export function onShellDesktopViewerChange(handler: (prefs: ViewerPrefs) => void): (() => void) | null {
  return trySubscribe("prefs", "onViewerChange", (payload) => {
    const prefs = parseViewerPrefs(payload);
    if (prefs) handler(prefs);
  });
}

/** Subscribe to app-prefs changes (every host view in every window gets the
 *  broadcast). Malformed payloads are dropped. Returns the unsubscribe. */
export function onShellPrefsChange(handler: (prefs: StripPrefs) => void): () => void {
  return subscribe("prefs", "onChange", (payload) => {
    const prefs = parseStripPrefs(payload);
    if (prefs) handler(prefs);
  });
}

/** One reclaimable chord spec uploaded to a guest (`web:chords`) — the
 *  SPA-enumerated reclaim predicate (lib/web-chord-table.ts); main matches
 *  `before-input-event` against it with exact modifier equality. */
export interface ShellWebChord {
  code: string;
  ctrl: boolean;
  meta: boolean;
  shift: boolean;
  alt: boolean;
}

/** The bridge's `web` group — the web tile's native-engine channels. Shipped
 *  whole in one shell release, so all fourteen members are required together:
 *  a bridge missing any of them narrows to null and the chrome falls back to
 *  the iframe engine rather than mounting controls the shell cannot drive.
 *  `create`'s third parameter is the retention identity (additive — an older
 *  shell's create ignores the extra argument; its guest simply never parks). */
interface ShellWebBridge {
  create: (tabKey: string, url: string, identity?: string, hostId?: string) => Promise<unknown>;
  destroy: (tabKey: string, hostId?: string) => Promise<unknown>;
  bounds: (
    tabKey: string,
    x: number,
    y: number,
    width: number,
    height: number,
    hostId?: string,
  ) => Promise<unknown>;
  visible: (tabKey: string, visible: boolean, hostId?: string) => Promise<unknown>;
  load: (tabKey: string, url: string, hostId?: string) => Promise<unknown>;
  reload: (tabKey: string, hostId?: string) => Promise<unknown>;
  back: (tabKey: string, hostId?: string) => Promise<unknown>;
  forward: (tabKey: string, hostId?: string) => Promise<unknown>;
  find: (
    tabKey: string,
    text: string,
    forward: boolean,
    findNext: boolean,
    hostId?: string,
  ) => Promise<unknown>;
  stopFind: (tabKey: string, hostId?: string) => Promise<unknown>;
  zoom: (tabKey: string, factor: number, hostId?: string) => Promise<unknown>;
  chords: (tabKey: string, chords: readonly ShellWebChord[], hostId?: string) => Promise<unknown>;
  devtools: (tabKey: string, hostId?: string) => Promise<unknown>;
  onEvent: (handler: (payload: unknown) => void) => () => void;
}

function isWebBridge(value: unknown): value is ShellWebBridge {
  if (typeof value !== "object" || value === null) return false;
  return (
    "create" in value &&
    typeof value.create === "function" &&
    "destroy" in value &&
    typeof value.destroy === "function" &&
    "bounds" in value &&
    typeof value.bounds === "function" &&
    "visible" in value &&
    typeof value.visible === "function" &&
    "load" in value &&
    typeof value.load === "function" &&
    "reload" in value &&
    typeof value.reload === "function" &&
    "back" in value &&
    typeof value.back === "function" &&
    "forward" in value &&
    typeof value.forward === "function" &&
    "find" in value &&
    typeof value.find === "function" &&
    "stopFind" in value &&
    typeof value.stopFind === "function" &&
    "zoom" in value &&
    typeof value.zoom === "function" &&
    "chords" in value &&
    typeof value.chords === "function" &&
    "devtools" in value &&
    typeof value.devtools === "function" &&
    "onEvent" in value &&
    typeof value.onEvent === "function"
  );
}

/** The `web` group when the bridge carries one — absent on older shells. */
function webBridge(): ShellWebBridge | null {
  const candidate = typeof window === "undefined" ? undefined : window.gridShell;
  if (typeof candidate !== "object" || candidate === null) return null;
  if (!("web" in candidate)) return null;
  return isWebBridge(candidate.web) ? candidate.web : null;
}

/** True when the shell can host web-tile guests (`gridShell.web` present). */
export function canShellWeb(): boolean {
  return webBridge() !== null;
}

/** A `web` group that also carries the optional `mode` invoker (newer shells). */
interface ShellWebModeBridge extends ShellWebBridge {
  mode: (hostId?: string) => Promise<unknown>;
}

/**
 * The `mode` invoker is additive to the `web` group (shells predating the
 * native engine's remote-native loading lack it), so it is narrowed separately
 * from `isWebBridge` — the fourteen-member set stays the engine gate and the
 * group stays usable without it.
 */
function isWebModeBridge(bridge: ShellWebBridge): bridge is ShellWebModeBridge {
  return "mode" in bridge && typeof Reflect.get(bridge, "mode") === "function";
}

function isWebModeOk(value: unknown): value is { ok: true; mode: WebNativeMode } {
  if (typeof value !== "object" || value === null) return false;
  if (!("ok" in value) || value.ok !== true) return false;
  if (!("mode" in value)) return false;
  return value.mode === "direct" || value.mode === "proxy" || value.mode === "legacy";
}

/**
 * The host's web-tile load mode (`direct`/`proxy`/`legacy`) as reported by
 * the shell — the renderer cannot derive it from `window.location.origin`
 * (an SSH host and the local daemon are both loopback). Resolves `"legacy"`
 * in a plain browser, on an older shell whose `web` group lacks the `mode`
 * invoker, on a rejected invoke, and on a malformed/denied result — today's
 * `toProxySrc` behavior. Never throws.
 */
export async function shellWebMode(): Promise<WebNativeMode> {
  const bridge = webBridge();
  if (!bridge || !isWebModeBridge(bridge)) return "legacy";
  const hostId = activeBundledHostId();
  let result: unknown;
  try {
    result = await (hostId ? bridge.mode(hostId) : bridge.mode());
  } catch {
    return "legacy";
  }
  return isWebModeOk(result) ? result.mode : "legacy";
}

let daemonOriginMemo: { originKey: string; promise: Promise<string | null> } | null = null;

/**
 * The rk daemon's loopback origin (`http://127.0.0.1:<health.tunnel>`) from
 * the SPA's own `/api/health` — the target a `proxy`-mode guest
 * (dialed from the rk host through the tunnel) can reach regardless of what
 * public name the viewer used. Keyed on active host origin so switching hosts
 * in bundled mode never reuses another host's tunnel port. Never throws.
 */
export function shellDaemonOrigin(): Promise<string | null> {
  const originKey = getActiveHostConnection().origin || "__default__";
  if (daemonOriginMemo && daemonOriginMemo.originKey === originKey) {
    return daemonOriginMemo.promise;
  }
  const read = getHealth().then(
    (health) => daemonLoopbackOrigin(health.tunnel),
    () => null,
  );
  const entry = { originKey, promise: read };
  daemonOriginMemo = entry;
  void read.then((origin) => {
    if (origin === null && daemonOriginMemo === entry) daemonOriginMemo = null;
  });
  return read;
}

/** A `web` group that also carries the optional `park` invoker (shells
 *  predating native-guest retention lack it — their tile-unmount path is
 *  destroy). */
interface ShellWebParkBridge extends ShellWebBridge {
  park: (tabKey: string, hostId?: string) => Promise<unknown>;
}

/**
 * The `park` invoker is additive to the `web` group (the `mode` precedent),
 * so it is narrowed separately from `isWebBridge` — the fourteen-member set
 * stays the engine gate and the group stays usable without it.
 */
function isWebParkBridge(bridge: ShellWebBridge): bridge is ShellWebParkBridge {
  return "park" in bridge && typeof Reflect.get(bridge, "park") === "function";
}

/** True when the shell can retain guests across tile unmounts
 *  (`web.park` present); on an older shell the unmount path stays destroy. */
export function canParkShellWebView(): boolean {
  const bridge = webBridge();
  return bridge !== null && isWebParkBridge(bridge);
}

export interface ShellWebRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

function isOkResult(result: unknown): boolean {
  return (
    typeof result === "object" && result !== null && "ok" in result && result.ok === true
  );
}

/**
 * Ask the shell to create the guest view for a web tab, loading `url`.
 * `identity` is the retention identity — an opaque string naming "this web
 * tab as shown in this desktop window" (the SPA-side tuple is the tmux
 * server + tmux window id + slot URL; main prefixes the desktop window and
 * host id from the sender's host view). A shell holding a parked guest with
 * a matching identity ADOPTS it instead of creating a new view; omitted (or
 * on an older shell, which ignores the extra argument) the guest can never
 * park. Resolves `false` outside the shell, on an older shell without the
 * `web` group, or when the shell rejects/denies the call. Never throws.
 */
export async function createShellWebView(
  tabKey: string,
  url: string,
  identity?: string,
): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? bridge.create(tabKey, url, identity, hostId) : bridge.create(tabKey, url, identity)));
  } catch {
    return false;
  }
}

/**
 * Destroy a web tab's guest view. Resolves `false` outside the shell, on an
 * older shell, or when the shell rejects/denies the call. Never throws.
 */
export async function destroyShellWebView(tabKey: string): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? bridge.destroy(tabKey, hostId) : bridge.destroy(tabKey)));
  } catch {
    return false;
  }
}

/**
 * Park a web tab's guest view — the tile-unmount retention path: the shell
 * hides the guest and retains it keyed by the identity given at create,
 * where a later `createShellWebView` with the same identity adopts it. An
 * identity-less guest is destroyed instead. Resolves `false` outside the
 * shell, on an older shell whose `web` group lacks the `park` invoker, or
 * when the shell rejects/denies the call (an unknown tabKey included — a
 * guest the chrome already destroyed parks as a no-op). Never throws.
 */
export async function parkShellWebView(tabKey: string): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge || !isWebParkBridge(bridge)) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? bridge.park(tabKey, hostId) : bridge.park(tabKey)));
  } catch {
    return false;
  }
}

/**
 * Position a guest view over its tile's content rect (viewport coordinates —
 * the host view fills the window content area, so no offset applies). The
 * shell parks bounds sent while the guest is hidden and applies them on show.
 * Resolves `false` outside the shell, on an older shell, or when the shell
 * rejects/denies the call. Never throws.
 */
export async function setShellWebViewBounds(
  tabKey: string,
  rect: ShellWebRect,
): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(
      await (hostId
        ? bridge.bounds(tabKey, rect.x, rect.y, rect.width, rect.height, hostId)
        : bridge.bounds(tabKey, rect.x, rect.y, rect.width, rect.height)),
    );
  } catch {
    return false;
  }
}

/**
 * Show or hide a guest view. Resolves `false` outside the shell, on an older
 * shell, or when the shell rejects/denies the call. Never throws.
 */
export async function setShellWebViewVisible(
  tabKey: string,
  visible: boolean,
): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? bridge.visible(tabKey, visible, hostId) : bridge.visible(tabKey, visible)));
  } catch {
    return false;
  }
}

/**
 * Navigate a guest view to `url`. Resolves `false` outside the shell, on an
 * older shell, or when the shell rejects/denies the call. Never throws.
 */
export async function loadShellWebView(tabKey: string, url: string): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? bridge.load(tabKey, url, hostId) : bridge.load(tabKey, url)));
  } catch {
    return false;
  }
}

/**
 * Reload a guest view. Resolves `false` outside the shell, on an older shell,
 * or when the shell rejects/denies the call. Never throws.
 */
export async function reloadShellWebView(tabKey: string): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? bridge.reload(tabKey, hostId) : bridge.reload(tabKey)));
  } catch {
    return false;
  }
}

/**
 * Step a guest view's history back. A call at the boundary is a main-side
 * no-op. Resolves `false` outside the shell, on an older shell, or when the
 * shell rejects/denies the call. Never throws.
 */
export async function goBackShellWebView(tabKey: string): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? bridge.back(tabKey, hostId) : bridge.back(tabKey)));
  } catch {
    return false;
  }
}

/**
 * Step a guest view's history forward. Same never-throw shape as
 * `goBackShellWebView`.
 */
export async function goForwardShellWebView(tabKey: string): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? bridge.forward(tabKey, hostId) : bridge.forward(tabKey)));
  } catch {
    return false;
  }
}

/**
 * Start or step a find-in-page search in a guest view; match ordinals arrive
 * on the `find` relay. Resolves `false` outside the shell, on an older shell,
 * or when the shell rejects/denies the call. Never throws.
 */
export async function findShellWebView(
  tabKey: string,
  text: string,
  opts: { forward: boolean; findNext: boolean },
): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(
      await (hostId
        ? bridge.find(tabKey, text, opts.forward, opts.findNext, hostId)
        : bridge.find(tabKey, text, opts.forward, opts.findNext)),
    );
  } catch {
    return false;
  }
}

/**
 * Stop a guest view's active find and clear its highlights. Same never-throw
 * shape as `findShellWebView`.
 */
export async function stopFindShellWebView(tabKey: string): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? bridge.stopFind(tabKey, hostId) : bridge.stopFind(tabKey)));
  } catch {
    return false;
  }
}

/**
 * Apply the SPA's zoom bucket to a guest view's renderer. The shell applies
 * what it is handed and stores nothing — Chromium's per-host zoom store in
 * the guest partition fights the bucket, so the engine re-sends on every
 * navigation. Resolves `false` outside the shell, on an older shell, or when
 * the shell rejects/denies the call. Never throws.
 */
export async function setShellWebViewZoom(tabKey: string, factor: number): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? bridge.zoom(tabKey, factor, hostId) : bridge.zoom(tabKey, factor)));
  } catch {
    return false;
  }
}

/**
 * Upload a guest's reclaimable chord table (the SPA-enumerated reclaim
 * predicate — main matches `before-input-event` against it). Resolves `false`
 * outside the shell, on an older shell, or when the shell rejects/denies the
 * call. Never throws.
 */
export async function setShellWebViewChords(
  tabKey: string,
  chords: readonly ShellWebChord[],
): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? bridge.chords(tabKey, chords, hostId) : bridge.chords(tabKey, chords)));
  } catch {
    return false;
  }
}

/**
 * Open detached DevTools for a guest view. Resolves `false` outside the
 * shell, on an older shell, or when the shell rejects/denies the call. Never
 * throws.
 */
export async function openShellWebViewDevTools(tabKey: string): Promise<boolean> {
  const bridge = webBridge();
  if (!bridge) return false;
  const hostId = activeBundledHostId();
  try {
    return isOkResult(await (hostId ? bridge.devtools(tabKey, hostId) : bridge.devtools(tabKey)));
  } catch {
    return false;
  }
}

/** One relayed guest event, demuxed SPA-side by `tabKey`. Mirrors the shell's
 *  `web:event` relay table; a newer shell may relay kinds this SPA does not
 *  know — those parse to null and are dropped. */
export type ShellWebEvent =
  | { tabKey: string; kind: "title"; title: string }
  | { tabKey: string; kind: "favicon"; favicons: string[] }
  | { tabKey: string; kind: "loading"; loading: boolean }
  | { tabKey: string; kind: "failed"; code: number; description: string; url: string }
  | { tabKey: string; kind: "url"; url: string; canGoBack: boolean; canGoForward: boolean; httpStatus?: number }
  | { tabKey: string; kind: "focus" }
  | { tabKey: string; kind: "zoom"; direction: "in" | "out" }
  | { tabKey: string; kind: "find"; active: number; total: number; final: boolean }
  | { tabKey: string; kind: "chord"; key: string; code: string; ctrlKey: boolean; metaKey: boolean; shiftKey: boolean; altKey: boolean };

/** Structural parse of one relay payload; null for anything malformed or an
 *  unknown kind (a newer shell may relay kinds this SPA does not know). */
export function parseShellWebEvent(payload: unknown): ShellWebEvent | null {
  if (typeof payload !== "object" || payload === null) return null;
  if (!("tabKey" in payload) || typeof payload.tabKey !== "string") return null;
  if (!("kind" in payload) || typeof payload.kind !== "string") return null;
  const tabKey = payload.tabKey;
  switch (payload.kind) {
    case "title":
      if (!("title" in payload) || typeof payload.title !== "string") return null;
      return { tabKey, kind: "title", title: payload.title };
    case "favicon": {
      if (!("favicons" in payload) || !Array.isArray(payload.favicons)) return null;
      // One bad entry drops only itself — the rest of the list still parses.
      const favicons = payload.favicons.filter(
        (favicon): favicon is string => typeof favicon === "string",
      );
      return { tabKey, kind: "favicon", favicons };
    }
    case "loading":
      if (!("loading" in payload) || typeof payload.loading !== "boolean") return null;
      return { tabKey, kind: "loading", loading: payload.loading };
    case "failed":
      if (!("code" in payload) || typeof payload.code !== "number") return null;
      if (!("description" in payload) || typeof payload.description !== "string") return null;
      if (!("url" in payload) || typeof payload.url !== "string") return null;
      return { tabKey, kind: "failed", code: payload.code, description: payload.description, url: payload.url };
    case "url":
      if (!("url" in payload) || typeof payload.url !== "string") return null;
      if (!("canGoBack" in payload) || typeof payload.canGoBack !== "boolean") return null;
      if (!("canGoForward" in payload) || typeof payload.canGoForward !== "boolean") return null;
      // httpStatus rides did-navigate only (in-page navigation omits it); a
      // present-but-wrong-typed field is malformed, like every kind.
      if ("httpStatus" in payload && payload.httpStatus !== undefined) {
        if (typeof payload.httpStatus !== "number") return null;
        return { tabKey, kind: "url", url: payload.url, canGoBack: payload.canGoBack, canGoForward: payload.canGoForward, httpStatus: payload.httpStatus };
      }
      return { tabKey, kind: "url", url: payload.url, canGoBack: payload.canGoBack, canGoForward: payload.canGoForward };
    case "focus":
      return { tabKey, kind: "focus" };
    case "zoom":
      if (!("direction" in payload)) return null;
      if (payload.direction !== "in" && payload.direction !== "out") return null;
      return { tabKey, kind: "zoom", direction: payload.direction };
    case "find":
      if (!("active" in payload) || typeof payload.active !== "number") return null;
      if (!("total" in payload) || typeof payload.total !== "number") return null;
      if (!("final" in payload) || typeof payload.final !== "boolean") return null;
      return { tabKey, kind: "find", active: payload.active, total: payload.total, final: payload.final };
    case "chord":
      if (!("key" in payload) || typeof payload.key !== "string") return null;
      if (!("code" in payload) || typeof payload.code !== "string") return null;
      if (!("ctrlKey" in payload) || typeof payload.ctrlKey !== "boolean") return null;
      if (!("metaKey" in payload) || typeof payload.metaKey !== "boolean") return null;
      if (!("shiftKey" in payload) || typeof payload.shiftKey !== "boolean") return null;
      if (!("altKey" in payload) || typeof payload.altKey !== "boolean") return null;
      return { tabKey, kind: "chord", key: payload.key, code: payload.code, ctrlKey: payload.ctrlKey, metaKey: payload.metaKey, shiftKey: payload.shiftKey, altKey: payload.altKey };
    default:
      return null;
  }
}

/** Subscribe to the relay. Returns the unsubscribe — ALWAYS, including the
 *  no-op disposer outside the shell — so a mount effect can return it
 *  unconditionally. Malformed payloads are dropped before `handler`. */
export function onShellWebEvent(handler: (event: ShellWebEvent) => void): () => void {
  const bridge = webBridge();
  if (!bridge) return () => {};
  return bridge.onEvent((payload: unknown) => {
    const event = parseShellWebEvent(payload);
    if (event) handler(event);
  });
}

/** System sleep / lock-screen transition broadcast by the desktop shell. */
export interface ShellPowerState {
  suspended: boolean;
}

interface ShellPowerBridge {
  onChange: (handler: (payload: unknown) => void) => () => void;
}

function isPowerBridge(value: unknown): value is ShellPowerBridge {
  if (typeof value !== "object" || value === null) return false;
  return "onChange" in value && typeof value.onChange === "function";
}

function powerBridge(): ShellPowerBridge | null {
  const candidate = typeof window === "undefined" ? undefined : window.gridShell;
  if (typeof candidate !== "object" || candidate === null) return null;
  if (!("power" in candidate)) return null;
  return isPowerBridge(candidate.power) ? candidate.power : null;
}

function parseShellPowerState(payload: unknown): ShellPowerState | null {
  if (typeof payload !== "object" || payload === null) return null;
  if (!("suspended" in payload) || typeof payload.suspended !== "boolean") return null;
  return { suspended: payload.suspended };
}

/** True when the desktop shell exposes `gridShell.power.onChange`. */
export function canSubscribeShellPower(): boolean {
  return powerBridge() !== null;
}

/** Subscribe to desktop-shell OS sleep / lock-screen transitions (`power:changed`).
 *  Non-throwing: degrades to a no-op disposer outside the shell or on older
 *  shells lacking the `power` group, and drops malformed payloads. */
export function onShellPowerChanged(handler: (state: ShellPowerState) => void): () => void {
  const bridge = powerBridge();
  if (!bridge) return () => {};
  try {
    const disposer = bridge.onChange((payload: unknown) => {
      const parsed = parseShellPowerState(payload);
      if (parsed) handler(parsed);
    });
    return typeof disposer === "function" ? disposer : () => {};
  } catch {
    return () => {};
  }
}

// ── Local Daemon controls ───────────────────────────────────────────────────

export type ShellLocalDaemonStatus =
  | { installed: false; mode?: "none"; classification?: string; summary?: string; recoveryHint?: string }
  | {
      installed: true;
      state: "stopped" | "wedged";
      version: string | null;
      origin: string;
      mode?: "supervised" | "legacy";
      classification?: string;
      summary?: string;
      recoveryHint?: string;
      enginesRunning?: number;
    }
  | {
      installed: true;
      state: "running";
      version: string | null;
      origin: string;
      hostname: string;
      sessions: number | null;
      mode?: "supervised" | "legacy";
      classification?: string;
      summary?: string;
      recoveryHint?: string;
      enginesRunning?: number;
    };

export function canControlShellLocalDaemon(): boolean {
  const ld = bridgeGroup("localDaemon");
  return (
    typeof ld?.status === "function" &&
    typeof ld?.start === "function" &&
    typeof ld?.restart === "function" &&
    typeof ld?.stop === "function"
  );
}

export async function getShellLocalDaemonStatus(): Promise<ShellLocalDaemonStatus | null> {
  const fn = bridgeGroup("localDaemon")?.status;
  if (typeof fn !== "function") return null;
  try {
    const raw: unknown = await fn();
    if (typeof raw !== "object" || raw === null || !("ok" in raw) || raw.ok !== true || !("status" in raw)) {
      return null;
    }
    const st = raw.status;
    if (typeof st !== "object" || st === null || !("installed" in st) || typeof st.installed !== "boolean") {
      return null;
    }
    return st as ShellLocalDaemonStatus;
  } catch {
    return null;
  }
}

async function runShellLocalDaemonVerb(
  verb: "start" | "restart" | "stop",
): Promise<{ ok: true } | { ok: false; error: string }> {
  const fn = bridgeGroup("localDaemon")?.[verb];
  if (typeof fn !== "function") {
    return { ok: false, error: "Local server controls unavailable" };
  }
  try {
    const raw: unknown = await fn();
    if (typeof raw === "object" && raw !== null && "ok" in raw) {
      if (raw.ok === true) return { ok: true };
      if ("error" in raw && typeof raw.error === "string") return { ok: false, error: raw.error };
    }
  } catch {
    return { ok: false, error: "Local server control request failed" };
  }
  return { ok: false, error: `Failed to ${verb} local server` };
}

export function startShellLocalDaemon(): Promise<{ ok: true } | { ok: false; error: string }> {
  return runShellLocalDaemonVerb("start");
}

export function restartShellLocalDaemon(): Promise<{ ok: true } | { ok: false; error: string }> {
  return runShellLocalDaemonVerb("restart");
}

export function stopShellLocalDaemon(): Promise<{ ok: true } | { ok: false; error: string }> {
  return runShellLocalDaemonVerb("stop");
}

export type ShellLocalDaemonLifecyclePhase =
  | "idle"
  | "not_installed"
  | "stopped"
  | "starting"
  | "running"
  | "failed"
  | "wedged";

export interface ShellLocalDaemonLifecycleEvent {
  phase: ShellLocalDaemonLifecyclePhase;
  origin?: string;
  hostname?: string;
  hostId?: string;
  version?: string | null;
  autoStart?: boolean;
  classification?: string;
  error?: string;
  recoveryHint?: string;
  timestamp: number;
}

const LOCAL_DAEMON_LIFECYCLE_PHASES = new Set<ShellLocalDaemonLifecyclePhase>([
  "idle",
  "not_installed",
  "stopped",
  "starting",
  "running",
  "failed",
  "wedged",
]);

function parseShellLocalDaemonLifecycleEvent(raw: unknown): ShellLocalDaemonLifecycleEvent | null {
  if (typeof raw !== "object" || raw === null) return null;
  const rec = raw as Record<string, unknown>;
  if (typeof rec.phase !== "string" || !LOCAL_DAEMON_LIFECYCLE_PHASES.has(rec.phase as ShellLocalDaemonLifecyclePhase)) {
    return null;
  }
  const timestamp = typeof rec.timestamp === "number" && Number.isFinite(rec.timestamp) ? rec.timestamp : Date.now();
  return {
    phase: rec.phase as ShellLocalDaemonLifecyclePhase,
    ...(typeof rec.origin === "string" ? { origin: rec.origin } : {}),
    ...(typeof rec.hostname === "string" ? { hostname: rec.hostname } : {}),
    ...(typeof rec.hostId === "string" ? { hostId: rec.hostId } : {}),
    ...(typeof rec.version === "string" || rec.version === null ? { version: rec.version } : {}),
    ...(typeof rec.autoStart === "boolean" ? { autoStart: rec.autoStart } : {}),
    ...(typeof rec.classification === "string" ? { classification: rec.classification } : {}),
    ...(typeof rec.error === "string" ? { error: rec.error } : {}),
    ...(typeof rec.recoveryHint === "string" ? { recoveryHint: rec.recoveryHint } : {}),
    timestamp,
  };
}

export async function getShellLocalDaemonLifecycle(): Promise<ShellLocalDaemonLifecycleEvent | null> {
  const fn = bridgeGroup("localDaemon")?.lifecycle;
  if (typeof fn !== "function") return null;
  try {
    const raw: unknown = await fn();
    if (typeof raw !== "object" || raw === null || !("ok" in raw) || raw.ok !== true || !("lifecycle" in raw)) {
      return null;
    }
    return parseShellLocalDaemonLifecycleEvent(raw.lifecycle);
  } catch {
    return null;
  }
}

export function onShellLocalDaemonLifecycle(
  handler: (event: ShellLocalDaemonLifecycleEvent) => void,
): (() => void) | null {
  return trySubscribe("localDaemon", "onLifecycle", (payload) => {
    const parsed = parseShellLocalDaemonLifecycleEvent(payload);
    if (parsed) handler(parsed);
  });
}

function parseAutoStartFromPrefs(raw: unknown): boolean | null {
  if (typeof raw !== "object" || raw === null || !("localDaemon" in raw)) return null;
  const ld = (raw as { localDaemon: unknown }).localDaemon;
  if (typeof ld !== "object" || ld === null || !("autoStart" in ld)) return null;
  return typeof (ld as { autoStart: unknown }).autoStart === "boolean"
    ? (ld as { autoStart: boolean }).autoStart
    : null;
}

export function canConfigureShellLocalDaemonAutoStart(): boolean {
  const ld = bridgeGroup("localDaemon");
  return (
    typeof ld?.getAutoStart === "function" ||
    typeof ld?.setAutoStart === "function"
  );
}

export async function getShellLocalDaemonAutoStart(): Promise<boolean | null> {
  const fn = bridgeGroup("localDaemon")?.getAutoStart;
  if (typeof fn === "function") {
    try {
      const raw: unknown = await fn();
      if (
        typeof raw === "object" &&
        raw !== null &&
        "ok" in raw &&
        raw.ok === true &&
        "autoStart" in raw &&
        typeof (raw as { autoStart: unknown }).autoStart === "boolean"
      ) {
        return (raw as { autoStart: boolean }).autoStart;
      }
    } catch {
      return null;
    }
  }
  return parseAutoStartFromPrefs(await getAppPrefs());
}

export async function setShellLocalDaemonAutoStart(enabled: boolean): Promise<boolean> {
  const fn = bridgeGroup("localDaemon")?.setAutoStart;
  if (typeof fn === "function") {
    try {
      return isOkResult(await fn(enabled));
    } catch {
      return false;
    }
  }
  return writeAppPref("localDaemon.autoStart", enabled);
}

export function onShellLocalDaemonAutoStartChange(
  handler: (autoStart: boolean) => void,
): (() => void) | null {
  return trySubscribe("prefs", "onViewerChange", (payload) => {
    const parsed = parseAutoStartFromPrefs(payload);
    if (parsed !== null) handler(parsed);
  });
}

// ── Local Tailnet status & controls (this computer, even in remote views) ──

export interface ShellLocalTailnetSnapshot {
  localDaemon: ShellLocalDaemonStatus | null;
  transportAvailable: boolean;
  tailscale: TailscaleSignal | null;
}

export function canQueryShellLocalTailnet(): boolean {
  return typeof bridgeGroup("tailscale")?.localStatus === "function";
}

function parseLocalTailnetSnapshot(raw: unknown): ShellLocalTailnetSnapshot | null {
  if (typeof raw !== "object" || raw === null || !("ok" in raw) || raw.ok !== true) {
    return null;
  }
  const rec = raw as Record<string, unknown>;
  const rawDaemon = rec.localDaemon;
  const localDaemon =
    typeof rawDaemon === "object" &&
    rawDaemon !== null &&
    "installed" in rawDaemon &&
    typeof (rawDaemon as Record<string, unknown>).installed === "boolean"
      ? (rawDaemon as ShellLocalDaemonStatus)
      : null;
  const transportAvailable = rec.transportAvailable === true;
  const tailscale =
    rec.tailscale !== null && rec.tailscale !== undefined && typeof rec.tailscale === "object"
      ? narrowTailscaleSignal(rec.tailscale)
      : null;
  return { localDaemon, transportAvailable, tailscale };
}

export async function getShellLocalTailnetStatus(): Promise<ShellLocalTailnetSnapshot | null> {
  const fn = bridgeGroup("tailscale")?.localStatus;
  if (typeof fn !== "function") return null;
  try {
    return parseLocalTailnetSnapshot(await fn());
  } catch {
    return null;
  }
}

export async function setShellLocalTailnetEnabled(
  enabled: boolean,
): Promise<({ ok: true } & ShellLocalTailnetSnapshot) | { ok: false; error: string }> {
  const fn = bridgeGroup("tailscale")?.localEnable;
  if (typeof fn !== "function") {
    return { ok: false, error: "Local Tailscale controls unavailable" };
  }
  try {
    const raw: unknown = await fn(enabled);
    const parsed = parseLocalTailnetSnapshot(raw);
    if (parsed) return { ok: true, ...parsed };
    if (typeof raw === "object" && raw !== null && "error" in raw && typeof raw.error === "string") {
      return { ok: false, error: raw.error };
    }
  } catch {
    return { ok: false, error: "Failed to contact local Grid server" };
  }
  return { ok: false, error: "Failed to update local Tailscale setting" };
}

export async function retryShellLocalTailnet(): Promise<
  ({ ok: true } & ShellLocalTailnetSnapshot) | { ok: false; error: string }
> {
  const fn = bridgeGroup("tailscale")?.localRetry;
  if (typeof fn !== "function") {
    return { ok: false, error: "Local Tailscale retry unavailable" };
  }
  try {
    const raw: unknown = await fn();
    const parsed = parseLocalTailnetSnapshot(raw);
    if (parsed) return { ok: true, ...parsed };
    if (typeof raw === "object" && raw !== null && "error" in raw && typeof raw.error === "string") {
      return { ok: false, error: raw.error };
    }
  } catch {
    return { ok: false, error: "Failed to contact local Grid server" };
  }
  return { ok: false, error: "Failed to retry local Tailscale" };
}

export type PlanLinkClassification = Extract<TerminalLinkClassification, { kind: "plan" }>;

/**
 * Open a classified `/plan/$id` terminal link in-app (same host), via the
 * Desktop Shell host bridge (remote shell-registered host), or externally as a
 * fallback.
 */
export function openTerminalPlanLink(
  uri: string,
  classification: PlanLinkClassification,
  navigateSelf: (target: {
    to: "/plan/$id";
    params: { id: string };
    search: PlanLinkClassification["search"];
    hash?: string;
  }) => void,
): void {
  if (classification.scope === "self") {
    try {
      navigateSelf({
        to: "/plan/$id",
        params: { id: classification.planId },
        search: classification.search,
        hash: classification.hash || undefined,
      });
      return;
    } catch {
      window.open(uri, "_blank", "noopener,noreferrer");
      return;
    }
  }
  if (classification.scope === "remote" && isShell() && classification.hostId) {
    const path = planRoutePath(classification.planId, classification.search, classification.hash);
    if (canOpenShellHostPath()) void openShellHostPath(classification.hostId, path);
    else void switchShellServer(classification.hostId);
    return;
  }
  window.open(uri, "_blank", "noopener,noreferrer");
}
