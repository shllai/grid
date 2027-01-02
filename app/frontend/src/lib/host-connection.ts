/**
 * HostConnection — client-side host binding, API version negotiation, TLS/426
 * fail-closed state, and host-scoped URL / storage resolution.
 *
 * In browser / legacy Electron viewer mode (`window.location.protocol !== "grid-app:"`
 * and no explicit bundled connection), `mode` is `"viewer"` and root-relative
 * paths (`/api/*`, `/ws/*`) stay root-relative for 100% browser parity.
 *
 * In opt-in bundled Electron UI mode (`grid-app://ui/`), `bootstrapBundledHostConnection`
 * reads the main-process authoritative binding (`window.gridShell.host`), probes
 * `GET <origin>/api/health`, negotiates `[GRID_CLIENT_API_MIN, GRID_CLIENT_API_MAX]`,
 * and tracks `offline` / `connecting` / `connected` / `cert_error` /
 * `version_incompatible` / `disconnected`.
 */

import { useEffect, useState, useSyncExternalStore } from "react";
import type { ShellLocalTransportStatus } from "./shell";

interface ShellTransportBridge {
  getStatus?: () => Promise<unknown>;
  onStatusChanged?: (handler: (payload: unknown) => void) => () => void;
  onReconnect?: (handler: (payload: unknown) => void) => () => void;
}

function readShellTransportBridge(): ShellTransportBridge | null {
  if (typeof window === "undefined") return null;
  const gs = (window as { gridShell?: unknown }).gridShell;
  if (typeof gs !== "object" || gs === null || !("transport" in gs)) return null;
  const tr = (gs as { transport: unknown }).transport;
  if (typeof tr !== "object" || tr === null) return null;
  return tr as ShellTransportBridge;
}

function isLocalTransportStatus(raw: unknown): raw is ShellLocalTransportStatus {
  if (typeof raw !== "object" || raw === null) return false;
  const phase = Reflect.get(raw, "phase");
  return (
    phase === "ready" ||
    phase === "restarting" ||
    phase === "tailnet_disabled" ||
    phase === "tailnet_not_ready" ||
    phase === "unavailable"
  );
}

export const GRID_CLIENT_API_CURRENT = 2;
export const GRID_CLIENT_API_MIN = 2;
export const GRID_CLIENT_API_MAX = 2;
export const GRID_API_VERSION_HEADER = "X-Grid-Api-Version";
export const OFFLINE_HOST_SENTINEL = "__offline__";

export type HostConnectionMode = "bundled" | "viewer";

export type HostConnectionStatus =
  | "offline"
  | "connecting"
  | "connected"
  | "auth_required"
  | "id_conflict"
  | "cert_error"
  | "version_incompatible"
  | "disconnected";

export interface HostApiVersionInfo {
  current?: number;
  min?: number;
  max?: number;
  header?: string;
}

export interface HostHealthSummary {
  status: string;
  host_id?: string;
  hostname?: string;
  os?: string;
  version?: string;
  serverMode?: string;
  canonicalUrl?: string;
  instanceName?: string;
  instanceColor?: string;
  api?: HostApiVersionInfo;
  host?: {
    id?: string;
    hostname?: string;
    os?: string;
    arch?: string;
    instanceName?: string;
    instanceColor?: string;
    canonicalUrl?: string;
  };
}

export interface HostConnection {
  hostId: string | null;
  durableHostId?: string | null;
  expectedHostId?: string | null;
  reportedHostId?: string | null;
  name: string | null;
  origin: string;
  wsOrigin: string;
  canonicalUrl?: string | null;
  mode: HostConnectionMode;
  negotiatedApiVersion: number | null;
  health: HostHealthSummary | null;
  status: HostConnectionStatus;
  error: string | null;
  errorCode: string | null;
}

export interface ShellHostBinding {
  mode: HostConnectionMode;
  hostId: string | null;
  verifiedHostId?: string | null;
  verified?: boolean;
  name: string | null;
  origin: string | null;
  canonicalUrl?: string;
}

/**
 * Strictly in-memory, host-scoped bearer token store for HTTP 401 login
 * recovery. NEVER written to hosts.yaml, hosts.json, localStorage, or logs,
 * and NEVER sent to any other host origin or web-tile guest partition.
 */
const inMemoryHostTokens = new Map<string, string>();

function syncMainHostAuthToken(hostId: string, token: string | null): void {
  if (typeof window === "undefined") return;
  const gs = (window as { gridShell?: unknown }).gridShell;
  if (typeof gs !== "object" || gs === null || !("host" in gs)) return;
  const h = (gs as { host: unknown }).host;
  if (typeof h !== "object" || h === null || !("setAuthToken" in h)) return;
  const fn = (h as { setAuthToken: unknown }).setAuthToken;
  if (typeof fn === "function") {
    void Promise.resolve(fn(hostId, token)).catch(() => {});
  }
}

export function setHostAuthToken(hostId: string, token: string | null): void {
  if (!hostId) return;
  const trimmed = token?.trim() ?? "";
  if (trimmed === "") {
    inMemoryHostTokens.delete(hostId);
    syncMainHostAuthToken(hostId, null);
    return;
  }
  inMemoryHostTokens.set(hostId, trimmed);
  syncMainHostAuthToken(hostId, trimmed);
}

export function getHostAuthToken(hostId: string | null | undefined): string | null {
  if (!hostId) return null;
  return inMemoryHostTokens.get(hostId) ?? null;
}

export function clearHostAuthToken(hostId: string): void {
  setHostAuthToken(hostId, null);
}

export function clearAllHostAuthTokensForTest(): void {
  inMemoryHostTokens.clear();
}

export type ApiCompatibilityResult =
  | { ok: true; negotiated: number }
  | { ok: false; negotiated: null; error: string };

export function checkServerApiCompatibility(
  serverApi: HostApiVersionInfo | null | undefined,
  clientMin: number = GRID_CLIENT_API_MIN,
  clientMax: number = GRID_CLIENT_API_MAX,
): ApiCompatibilityResult {
  if (
    !Number.isInteger(clientMin) ||
    !Number.isInteger(clientMax) ||
    clientMin <= 0 ||
    clientMax < clientMin
  ) {
    return {
      ok: false,
      negotiated: null,
      error: `Invalid client API version range ${clientMin}..${clientMax}`,
    };
  }

  if (!serverApi || ((serverApi.min ?? 0) === 0 && (serverApi.max ?? 0) === 0)) {
    if (clientMin <= 1 && 1 <= clientMax) {
      return { ok: true, negotiated: 1 };
    }
    return {
      ok: false,
      negotiated: null,
      error: `Incompatible API version: client supports ${clientMin}..${clientMax}, legacy server assumes 1`,
    };
  }

  const sMin = serverApi.min;
  const sMax = serverApi.max;
  if (
    typeof sMin !== "number" ||
    typeof sMax !== "number" ||
    !Number.isInteger(sMin) ||
    !Number.isInteger(sMax) ||
    sMin <= 0 ||
    sMax < sMin
  ) {
    return {
      ok: false,
      negotiated: null,
      error: `Invalid server API version range ${String(sMin)}..${String(sMax)}`,
    };
  }

  if (clientMax < sMin || clientMin > sMax) {
    return {
      ok: false,
      negotiated: null,
      error: `Incompatible API version: client supports ${clientMin}..${clientMax}, server supports ${sMin}..${sMax}`,
    };
  }

  const overlapMin = Math.max(clientMin, sMin);
  const overlapMax = Math.min(clientMax, sMax);
  const preferred = serverApi.current;
  const negotiated =
    typeof preferred === "number" &&
    Number.isInteger(preferred) &&
    preferred >= overlapMin &&
    preferred <= overlapMax
      ? preferred
      : overlapMax;

  return { ok: true, negotiated };
}

export function toWsOrigin(httpOrigin: string): string {
  if (!httpOrigin) return "";
  try {
    const parsed = new URL(httpOrigin);
    if (parsed.protocol === "https:") return `wss://${parsed.host}`;
    if (parsed.protocol === "http:") return `ws://${parsed.host}`;
    if (parsed.protocol === "wss:" || parsed.protocol === "ws:") return parsed.origin;
  } catch {
    // fall through
  }
  return "";
}

export function isBundledUiLocation(): boolean {
  return typeof window !== "undefined" && window.location?.protocol === "grid-app:";
}

function defaultViewerConnection(): HostConnection {
  const origin =
    typeof window !== "undefined" && window.location && window.location.protocol !== "grid-app:"
      ? window.location.origin
      : "";
  const wsOrigin = toWsOrigin(origin);
  return {
    hostId: null,
    durableHostId: null,
    name: null,
    origin,
    wsOrigin,
    canonicalUrl: null,
    mode: isBundledUiLocation() ? "bundled" : "viewer",
    negotiatedApiVersion: isBundledUiLocation() ? null : GRID_CLIENT_API_CURRENT,
    health: null,
    status: isBundledUiLocation() ? "offline" : "connected",
    error: null,
    errorCode: null,
  };
}

let activeConnection: HostConnection = defaultViewerConnection();
let scopedHostConnection: HostConnection | null = null;
const listeners = new Set<() => void>();

function emitConnectionChange(): void {
  for (const listener of listeners) {
    listener();
  }
}

export function getActiveHostConnection(): HostConnection {
  return activeConnection;
}

/**
 * Returns the synchronously scoped host connection override (when inside
 * `runWithHostConnection`) or the active host connection.
 */
export function getEffectiveHostConnection(): HostConnection {
  return scopedHostConnection ?? activeConnection;
}

/**
 * Synchronously scopes `hostFetch` and `deduplicatedFetch` calls initiated
 * within `fn` to `conn` without mutating the global active host connection.
 */
export function runWithHostConnection<T>(
  conn: HostConnection | null | undefined,
  fn: () => T,
): T {
  if (!conn) return fn();
  const prev = scopedHostConnection;
  scopedHostConnection = conn;
  try {
    return fn();
  } finally {
    scopedHostConnection = prev;
  }
}

export function setActiveHostConnection(next: HostConnection): void {
  activeConnection = next;
  emitConnectionChange();
}

export function resetActiveHostConnectionForTest(): void {
  scopedHostConnection = null;
  activeConnection = defaultViewerConnection();
  emitConnectionChange();
}

export function subscribeHostConnection(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function useHostConnection(): HostConnection {
  return useSyncExternalStore(
    subscribeHostConnection,
    getActiveHostConnection,
    getActiveHostConnection,
  );
}

/**
 * Subscribe to Electron main process's single authoritative local private
 * tailnet transport & per-host route status (`window.gridShell.transport`).
 *
 * Returns `null` outside the desktop shell. Consumed both by the desktop
 * single-local-failure banner (SHL-230) and by Settings → Hosts diagnostics
 * (SHL-234) without coupling transport state to Settings forms.
 */
export function useLocalTransportStatus(): ShellLocalTransportStatus | null {
  const [status, setStatus] = useState<ShellLocalTransportStatus | null>(null);

  useEffect(() => {
    const bridge = readShellTransportBridge();
    if (!bridge || typeof bridge.getStatus !== "function") return;
    let cancelled = false;
    void Promise.resolve(bridge.getStatus())
      .then((initial) => {
        if (!cancelled && isLocalTransportStatus(initial)) setStatus(initial);
      })
      .catch(() => {});
    const unsub =
      typeof bridge.onStatusChanged === "function"
        ? bridge.onStatusChanged((next) => {
            if (!cancelled && isLocalTransportStatus(next)) setStatus(next);
          })
        : () => {};
    return () => {
      cancelled = true;
      unsub();
    };
  }, []);

  return status;
}

export function hostKeyForConnection(conn: HostConnection = activeConnection): string {
  if (conn.hostId) return conn.hostId;
  if (conn.origin) return conn.origin;
  return "default";
}

function isAbsoluteUrl(pathOrUrl: string): boolean {
  return /^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(pathOrUrl);
}

/**
 * Resolve a root-relative HTTP path (e.g. `/api/health`) against `conn`.
 * In viewer mode when `conn.origin` matches `window.location.origin` (or is
 * unset), returns the root-relative path unchanged so existing browser/test
 * expectations stay identical.
 */
export function resolveHostHttpUrl(
  pathOrUrl: string,
  conn: HostConnection = activeConnection,
): string {
  if (isAbsoluteUrl(pathOrUrl)) return pathOrUrl;
  const normalizedPath = pathOrUrl.startsWith("/") ? pathOrUrl : `/${pathOrUrl}`;
  if (!conn.origin) return normalizedPath;
  if (
    conn.mode === "viewer" &&
    typeof window !== "undefined" &&
    window.location &&
    conn.origin === window.location.origin
  ) {
    return normalizedPath;
  }
  return `${conn.origin.replace(/\/+$/, "")}${normalizedPath}`;
}

/**
 * Resolve a root-relative WebSocket path (e.g. `/ws/state`) against `conn`.
 */
export function resolveHostWsUrl(
  pathOrUrl: string,
  conn: HostConnection = activeConnection,
): string {
  if (isAbsoluteUrl(pathOrUrl)) return pathOrUrl;
  const normalizedPath = pathOrUrl.startsWith("/") ? pathOrUrl : `/${pathOrUrl}`;
  const wsOrigin = conn.wsOrigin || toWsOrigin(conn.origin);
  if (wsOrigin) return `${wsOrigin}${normalizedPath}`;
  if (typeof window !== "undefined" && window.location && window.location.protocol !== "grid-app:") {
    const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
    return `${proto}//${window.location.host}${normalizedPath}`;
  }
  return "";
}

/**
 * Namespace browser localStorage keys per host in bundled mode so two hosts
 * with identical workspace slugs or tab IDs never share local caches.
 */
export function hostStorageKey(
  baseKey: string,
  conn: HostConnection = activeConnection,
): string {
  if (conn.mode !== "bundled") return baseKey;
  const scope = conn.hostId || conn.origin || "offline";
  return `grid:host:${scope}:${baseKey}`;
}

const CERT_CODE_RE =
  /^(?:ERR_CERT_|CERT_|DEPTH_ZERO_SELF_SIGNED_CERT|SELF_SIGNED_CERT_IN_CHAIN|UNABLE_TO_VERIFY_LEAF_SIGNATURE|UNABLE_TO_GET_ISSUER_CERT|ERR_TLS_CERT_ALTNAME_INVALID|HOSTNAME_MISMATCH)/i;
const CERT_MSG_RE =
  /ERR_CERT_[A-Z0-9_]+|self[- ]signed certificate|unable to verify the first certificate|certificate has expired|certificate is not yet valid|hostname\/ip does not match certificate|ERR_TLS_CERT_ALTNAME_INVALID|unable to get local issuer certificate/i;

export function classifyConnectionError(err: unknown): {
  status: "cert_error" | "disconnected";
  code: string | null;
  message: string;
} {
  const queue: unknown[] = [err];
  let firstMsg = "Failed to connect to host";
  let foundMsg = false;
  let foundCode: string | null = null;

  for (let i = 0; i < queue.length && i < 6; i++) {
    const cur = queue[i];
    if (cur === null || cur === undefined) continue;
    if (typeof cur === "string") {
      if (!foundMsg && cur.trim()) {
        firstMsg = cur;
        foundMsg = true;
      }
      if (CERT_MSG_RE.test(cur)) {
        const match = cur.match(/ERR_CERT_[A-Z0-9_]+/i)?.[0] ?? foundCode ?? "CERT_ERROR";
        return { status: "cert_error", code: match, message: firstMsg };
      }
      continue;
    }
    if (typeof cur !== "object") continue;
    if ("code" in cur && typeof (cur as { code: unknown }).code === "string") {
      const c = (cur as { code: string }).code;
      if (!foundCode) foundCode = c;
      if (CERT_CODE_RE.test(c)) {
        const msg =
          "message" in cur && typeof (cur as { message: unknown }).message === "string"
            ? (cur as { message: string }).message
            : firstMsg;
        return { status: "cert_error", code: c, message: msg };
      }
    }
    if ("message" in cur && typeof (cur as { message: unknown }).message === "string") {
      const m = (cur as { message: string }).message;
      if (!foundMsg && m.trim()) {
        firstMsg = m;
        foundMsg = true;
      }
      if (CERT_MSG_RE.test(m)) {
        const match = m.match(/ERR_CERT_[A-Z0-9_]+/i)?.[0] ?? foundCode ?? "CERT_ERROR";
        return { status: "cert_error", code: match, message: firstMsg };
      }
    }
    if ("cause" in cur) queue.push((cur as { cause: unknown }).cause);
  }

  return { status: "disconnected", code: foundCode, message: firstMsg };
}

export function reportHostHttp426(
  conn: HostConnection = activeConnection,
  code?: string,
  message?: string,
): void {
  const next: HostConnection = {
    ...conn,
    negotiatedApiVersion: null,
    status: "version_incompatible",
    errorCode: code || "incompatible_api_version",
    error: message || "Server rejected API version (HTTP 426 Upgrade Required)",
  };
  if (
    activeConnection.mode === conn.mode &&
    activeConnection.hostId === conn.hostId &&
    activeConnection.origin === conn.origin
  ) {
    setActiveHostConnection(next);
  }
}

export class HostConnectionBlockedError extends Error {
  constructor(
    message: string,
    public readonly status: HostConnectionStatus,
    public readonly code?: string,
  ) {
    super(message);
    this.name = "HostConnectionBlockedError";
  }
}

function isApiPath(resolvedUrl: string): boolean {
  if (resolvedUrl.startsWith("/api/")) return true;
  try {
    return new URL(resolvedUrl).pathname.startsWith("/api/");
  } catch {
    return false;
  }
}

function isOriginMatchForAuth(resolvedUrl: string, conn: HostConnection): boolean {
  if (!conn.origin) return false;
  if (resolvedUrl.startsWith("/")) return conn.mode !== "bundled";
  try {
    const targetOrigin = new URL(resolvedUrl).origin;
    if (targetOrigin === conn.origin) return true;
    if (conn.canonicalUrl && targetOrigin === conn.canonicalUrl) return true;
  } catch {
    return false;
  }
  return false;
}

export function buildHostRequestInit(
  resolvedUrl: string,
  init: RequestInit | undefined,
  conn: HostConnection,
): RequestInit | undefined {
  const method = (init?.method ?? "GET").toUpperCase();
  const token = getHostAuthToken(conn.hostId);
  const attachAuth = token !== null && isOriginMatchForAuth(resolvedUrl, conn);
  const attachVersion = method === "POST" && isApiPath(resolvedUrl);

  if (!attachAuth && !attachVersion) {
    return init;
  }
  const headers = new Headers(init?.headers);
  if (attachVersion && !headers.has(GRID_API_VERSION_HEADER)) {
    const version = conn.negotiatedApiVersion ?? GRID_CLIENT_API_CURRENT;
    headers.set(GRID_API_VERSION_HEADER, String(version));
  }
  if (attachAuth && !headers.has("Authorization")) {
    headers.set("Authorization", `Bearer ${token}`);
  }
  return { ...init, headers };
}

export function reportHostHttp401(
  conn: HostConnection = activeConnection,
  message?: string,
): void {
  if (conn.hostId) {
    clearHostAuthToken(conn.hostId);
  }
  const next: HostConnection = {
    ...conn,
    status: "auth_required",
    errorCode: "unauthorized",
    error: message || "Authentication required — enter bearer token to connect",
  };
  if (
    activeConnection.mode === conn.mode &&
    activeConnection.hostId === conn.hostId &&
    activeConnection.origin === conn.origin
  ) {
    setActiveHostConnection(next);
  }
}

/**
 * Host-aware `fetch` wrapper used by `api/client.ts` and `api/grid-client.ts`.
 * - Resolves root-relative URLs against `conn.origin` when in bundled/remote mode
 * - Fails closed when bundled mode is `offline`, `auth_required`, `cert_error`,
 *   or `version_incompatible`
 * - Injects `X-Grid-Api-Version` on mutating `POST /api/*` calls
 * - Injects host-scoped in-memory `Authorization: Bearer` strictly for that host's origin
 * - Transitions `HostConnection` to `version_incompatible` on HTTP `426` and `auth_required` on HTTP `401`
 */
export async function hostFetch(
  pathOrUrl: string,
  init?: RequestInit,
  conn: HostConnection = getEffectiveHostConnection(),
): Promise<Response> {
  if (conn.mode === "bundled") {
    if (
      conn.status === "offline" ||
      conn.status === "auth_required" ||
      conn.status === "cert_error" ||
      conn.status === "version_incompatible" ||
      !conn.origin
    ) {
      throw new HostConnectionBlockedError(
        conn.error || `Host connection is ${conn.status}`,
        conn.status,
        conn.errorCode ?? undefined,
      );
    }
  }

  const resolvedUrl = resolveHostHttpUrl(pathOrUrl, conn);
  const nextInit = buildHostRequestInit(resolvedUrl, init, conn);
  let res: Response;
  try {
    res = await fetch(resolvedUrl, nextInit);
  } catch (err) {
    const classified = classifyConnectionError(err);
    if (classified.status === "cert_error" && conn.mode === "bundled") {
      setActiveHostConnection({
        ...conn,
        status: "cert_error",
        errorCode: classified.code,
        error: classified.message,
      });
    }
    throw err;
  }

  if (res.status === 401 && conn.mode === "bundled") {
    reportHostHttp401(conn, "Host requires authentication (HTTP 401 Unauthorized)");
  }

  if (res.status === 426) {
    let code = "incompatible_api_version";
    let message = "Incompatible API or schema version (HTTP 426 Upgrade Required)";
    try {
      const cloned: unknown = await res.clone().json();
      if (typeof cloned === "object" && cloned !== null) {
        if ("code" in cloned && typeof cloned.code === "string") code = cloned.code;
        if ("error" in cloned && typeof cloned.error === "string") message = cloned.error;
      }
    } catch {
      // keep fallback message
    }
    reportHostHttp426(conn, code, message);
  }

  return res;
}

interface ShellHostBridge {
  get: () => Promise<unknown>;
  onChanged?: (handler: () => void) => () => void;
}

interface ShellHostsProbeBridge {
  probe?: (url: string) => Promise<unknown>;
}

function readShellHostBridge(): ShellHostBridge | null {
  if (typeof window === "undefined") return null;
  const gs = (window as { gridShell?: unknown }).gridShell;
  if (typeof gs !== "object" || gs === null || !("host" in gs)) return null;
  const h = (gs as { host: unknown }).host;
  if (typeof h !== "object" || h === null || !("get" in h)) return null;
  if (typeof (h as { get: unknown }).get !== "function") return null;
  return h as ShellHostBridge;
}

function readShellHostsProbeBridge(): ShellHostsProbeBridge | null {
  if (typeof window === "undefined") return null;
  const gs = (window as { gridShell?: unknown }).gridShell;
  if (typeof gs !== "object" || gs === null || !("hosts" in gs)) return null;
  const hosts = (gs as { hosts: unknown }).hosts;
  if (typeof hosts !== "object" || hosts === null) return null;
  return hosts as ShellHostsProbeBridge;
}

function parseShellHostBinding(raw: unknown): ShellHostBinding | null {
  if (typeof raw !== "object" || raw === null) return null;
  const mode = "mode" in raw && (raw as { mode: unknown }).mode === "bundled" ? "bundled" : "viewer";
  const hostIdRaw = "hostId" in raw ? (raw as { hostId: unknown }).hostId : null;
  const verifiedHostIdRaw =
    "verifiedHostId" in raw ? (raw as { verifiedHostId: unknown }).verifiedHostId : null;
  const verifiedRaw = "verified" in raw ? (raw as { verified: unknown }).verified : undefined;
  const nameRaw = "name" in raw ? (raw as { name: unknown }).name : null;
  const originRaw = "origin" in raw ? (raw as { origin: unknown }).origin : null;
  const canonicalRaw = "canonicalUrl" in raw ? (raw as { canonicalUrl: unknown }).canonicalUrl : undefined;
  return {
    mode,
    hostId: typeof hostIdRaw === "string" ? hostIdRaw : null,
    verifiedHostId: typeof verifiedHostIdRaw === "string" ? verifiedHostIdRaw : null,
    verified: typeof verifiedRaw === "boolean" ? verifiedRaw : undefined,
    name: typeof nameRaw === "string" ? nameRaw : null,
    origin: typeof originRaw === "string" ? originRaw : null,
    canonicalUrl: typeof canonicalRaw === "string" ? canonicalRaw : undefined,
  };
}

function parseHealthSummary(raw: unknown): HostHealthSummary | null {
  if (typeof raw !== "object" || raw === null) return null;
  if (!("status" in raw) || typeof (raw as { status: unknown }).status !== "string") return null;
  return raw as HostHealthSummary;
}

export async function connectToBoundHost(
  binding: ShellHostBinding,
  probeFn?: (url: string) => Promise<unknown>,
): Promise<HostConnection> {
  if (
    binding.mode !== "bundled" ||
    !binding.hostId ||
    binding.hostId === OFFLINE_HOST_SENTINEL ||
    !binding.origin
  ) {
    const offline: HostConnection = {
      hostId: null,
      durableHostId: null,
      name: null,
      origin: "",
      wsOrigin: "",
      canonicalUrl: null,
      mode: binding.mode,
      negotiatedApiVersion: binding.mode === "bundled" ? null : GRID_CLIENT_API_CURRENT,
      health: null,
      status: binding.mode === "bundled" ? "offline" : "connected",
      error: null,
      errorCode: null,
    };
    setActiveHostConnection(offline);
    return offline;
  }

  const origin = binding.origin.replace(/\/+$/, "");
  const baseConn: HostConnection = {
    hostId: binding.hostId,
    durableHostId: binding.verifiedHostId ?? null,
    expectedHostId: binding.verifiedHostId ?? null,
    reportedHostId: null,
    name: binding.name,
    origin,
    wsOrigin: toWsOrigin(origin),
    canonicalUrl: binding.canonicalUrl ?? null,
    mode: "bundled",
    negotiatedApiVersion: null,
    health: null,
    status: "connecting",
    error: null,
    errorCode: null,
  };
  setActiveHostConnection(baseConn);

  try {
    const token = getHostAuthToken(binding.hostId);
    const reqHeaders = token ? { Authorization: `Bearer ${token}` } : undefined;
    const res = await fetch(`${origin}/api/health`, {
      method: "GET",
      ...(reqHeaders ? { headers: reqHeaders } : {}),
    });
    if (res.status === 401) {
      clearHostAuthToken(binding.hostId);
      const next: HostConnection = {
        ...baseConn,
        status: "auth_required",
        errorCode: "unauthorized",
        error: "Authentication required — enter bearer token to connect",
      };
      setActiveHostConnection(next);
      return next;
    }
    if (res.status === 426) {
      const next: HostConnection = {
        ...baseConn,
        status: "version_incompatible",
        errorCode: "incompatible_api_version",
        error: "Host rejected client API version (HTTP 426 Upgrade Required)",
      };
      setActiveHostConnection(next);
      return next;
    }
    if (!res.ok) {
      const next: HostConnection = {
        ...baseConn,
        status: "disconnected",
        errorCode: `HTTP_${res.status}`,
        error: `Health check failed with HTTP ${res.status}`,
      };
      setActiveHostConnection(next);
      return next;
    }
    const body: unknown = await res.json().catch(() => null);
    const health = parseHealthSummary(body);
    if (!health || health.status !== "ok") {
      const next: HostConnection = {
        ...baseConn,
        status: "disconnected",
        errorCode: "invalid_health",
        error: "Invalid /api/health payload from host",
      };
      setActiveHostConnection(next);
      return next;
    }

    const reportedHostId = health.host_id ?? health.host?.id ?? null;
    if (
      binding.verifiedHostId &&
      reportedHostId &&
      reportedHostId !== binding.verifiedHostId
    ) {
      const conflictConn: HostConnection = {
        ...baseConn,
        health,
        durableHostId: binding.verifiedHostId,
        expectedHostId: binding.verifiedHostId,
        reportedHostId,
        status: "id_conflict",
        errorCode: "host_id_mismatch",
        error: `Host at ${origin} reported identity ${reportedHostId}, expected ${binding.verifiedHostId}`,
      };
      setActiveHostConnection(conflictConn);
      return conflictConn;
    }

    const compat = checkServerApiCompatibility(
      health.api,
      GRID_CLIENT_API_MIN,
      GRID_CLIENT_API_MAX,
    );
    if (!compat.ok) {
      const next: HostConnection = {
        ...baseConn,
        health,
        durableHostId: reportedHostId,
        status: "version_incompatible",
        errorCode: "incompatible_api_version",
        error: compat.error,
      };
      setActiveHostConnection(next);
      return next;
    }

    // /api/health is unauthenticated; probe an authenticated API route when
    // connecting in bundled mode so GRID_API_TOKEN-protected hosts transition
    // immediately to auth_required before mounting the workspace UI.
    try {
      const authProbe = await fetch(`${origin}/api/grid/workspace`, {
        method: "GET",
        ...(reqHeaders ? { headers: reqHeaders } : {}),
      });
      if (authProbe && authProbe.status === 401) {
        clearHostAuthToken(binding.hostId);
        const next: HostConnection = {
          ...baseConn,
          health,
          durableHostId: health.host?.id ?? null,
          status: "auth_required",
          errorCode: "unauthorized",
          error: token
            ? "Bearer token rejected (HTTP 401 Unauthorized)"
            : "Host requires a bearer token (HTTP 401 Unauthorized)",
        };
        setActiveHostConnection(next);
        return next;
      }
    } catch {
      // Ignore secondary probe failures if /api/health already passed.
    }

    const connected: HostConnection = {
      ...baseConn,
      health,
      durableHostId: health.host?.id ?? null,
      negotiatedApiVersion: compat.negotiated,
      status: "connected",
      error: null,
      errorCode: null,
    };
    setActiveHostConnection(connected);
    return connected;
  } catch (err) {
    let classified = classifyConnectionError(err);

    // Chromium's renderer Fetch hides raw net::ERR_CERT_* behind TypeError("Failed to fetch").
    // Fall back to main-process probe (if available) to surface exact TLS cert diagnostics.
    if (classified.status !== "cert_error" && origin.startsWith("https://")) {
      const prober = probeFn ?? readShellHostsProbeBridge()?.probe;
      if (prober) {
        try {
          const probed: unknown = await prober(origin);
          if (typeof probed === "object" && probed !== null) {
            const certFlag = "certError" in probed && (probed as { certError: unknown }).certError === true;
            const probeErr = "error" in probed && typeof (probed as { error: unknown }).error === "string"
              ? (probed as { error: string }).error
              : "";
            const probeCode = "errorCode" in probed && typeof (probed as { errorCode: unknown }).errorCode === "string"
              ? (probed as { errorCode: string }).errorCode
              : null;
            if (certFlag || CERT_MSG_RE.test(probeErr) || (probeCode && CERT_CODE_RE.test(probeCode))) {
              classified = {
                status: "cert_error",
                code: probeCode ?? "ERR_CERT_AUTHORITY_INVALID",
                message: probeErr || "TLS certificate verification failed",
              };
            }
          }
        } catch {
          // ignore probe error
        }
      }
    }

    const failed: HostConnection = {
      ...baseConn,
      status: classified.status,
      errorCode: classified.code,
      error: classified.message,
    };
    setActiveHostConnection(failed);
    return failed;
  }
}

let bootstrapPromise: Promise<HostConnection> | null = null;
let bindingListenerRegistered = false;
let transportReconnectListenerRegistered = false;

/**
 * Bootstrap bundled-UI host connection once at app startup (when running on
 * `grid-app://ui/`). Returns immediately in viewer/browser mode.
 */
export async function bootstrapBundledHostConnection(): Promise<HostConnection> {
  if (!isBundledUiLocation()) {
    return getActiveHostConnection();
  }
  const bridge = readShellHostBridge();
  if (!bridge) {
    const offline: HostConnection = {
      hostId: null,
      durableHostId: null,
      name: null,
      origin: "",
      wsOrigin: "",
      canonicalUrl: null,
      mode: "bundled",
      negotiatedApiVersion: null,
      health: null,
      status: "offline",
      error: null,
      errorCode: null,
    };
    setActiveHostConnection(offline);
    return offline;
  }

  if (!bindingListenerRegistered && typeof bridge.onChanged === "function") {
    bindingListenerRegistered = true;
    bridge.onChanged(() => {
      void bridge.get().then((raw) => {
        const parsed = parseShellHostBinding(raw);
        if (parsed) void connectToBoundHost(parsed);
      });
    });
  }

  const transportBridge = readShellTransportBridge();
  if (
    !transportReconnectListenerRegistered &&
    transportBridge &&
    typeof transportBridge.onReconnect === "function"
  ) {
    transportReconnectListenerRegistered = true;
    transportBridge.onReconnect((payload) => {
      if (typeof payload !== "object" || payload === null) return;
      const hostId = Reflect.get(payload, "hostId");
      if (typeof hostId !== "string") return;
      const cur = getActiveHostConnection();
      if (cur.mode !== "bundled" || !cur.hostId) return;
      if (hostId !== cur.hostId && hostId !== cur.durableHostId) return;
      // Only re-run full connectToBoundHost when the view is NOT already
      // mounted/connected — an already-connected workspace keeps its DOM,
      // active Tab, focus, and unread state mounted while its WebSockets and
      // workspace context reconcile smoothly in place.
      if (cur.status === "disconnected" || cur.status === "connecting") {
        void bridge.get().then((raw) => {
          const parsed = parseShellHostBinding(raw);
          if (parsed) void connectToBoundHost(parsed);
        });
      }
    });
  }

  if (!bootstrapPromise) {
    bootstrapPromise = bridge
      .get()
      .then((raw) => {
        const parsed = parseShellHostBinding(raw);
        if (!parsed) {
          return connectToBoundHost({
            mode: "bundled",
            hostId: OFFLINE_HOST_SENTINEL,
            name: null,
            origin: null,
          });
        }
        return connectToBoundHost(parsed);
      })
      .finally(() => {
        bootstrapPromise = null;
      });
  }
  return bootstrapPromise;
}

export async function submitHostAuthToken(
  token: string,
  conn: HostConnection = activeConnection,
): Promise<HostConnection> {
  if (!conn.hostId || !conn.origin) {
    return conn;
  }
  const trimmed = token.trim();
  if (!trimmed) {
    return {
      ...conn,
      status: "auth_required",
      errorCode: "unauthorized",
      error: "Enter a non-empty bearer token",
    };
  }
  setHostAuthToken(conn.hostId, trimmed);
  return connectToBoundHost({
    mode: conn.mode,
    hostId: conn.hostId,
    verifiedHostId: conn.expectedHostId ?? conn.durableHostId ?? null,
    name: conn.name,
    origin: conn.origin,
    canonicalUrl: conn.canonicalUrl ?? undefined,
  });
}
