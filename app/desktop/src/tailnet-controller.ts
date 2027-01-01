/**
 * Pure (electron-free) connection state, routing classification, and local
 * gridd transport status derivation for Grid Desktop (SHL-230).
 *
 * Consumed by `main.ts` to:
 *   - Route tailnet host sessions (`persist:grid-host:<hostId>`) through local
 *     gridd's loopback HTTP CONNECT transport while retaining direct non-tailnet
 *     HTTPS and loopback sessions on `mode: "direct"`.
 *   - Fail closed (block tailnet requests when local gridd is unavailable) so
 *     Grid never silently falls back to OS DNS or system Tailscale.
 *   - Aggregate local transport outages into a single non-secret
 *     `LocalTransportStatus` snapshot exposed over `window.gridShell.transport`
 *     for both the desktop UI and SHL-234 Settings diagnostics.
 *   - Keep isolated single-host outages strictly scoped to that host.
 */

import { homedir } from "node:os";
import { GRID_CLIENT_API_CURRENT, GRID_API_VERSION_HEADER } from "./api-version";
import { isLoopbackOrigin } from "./recover";
import {
  TRANSPORT_TOKEN_HEADER,
  authorizeProxyLogin,
  classifyTransportError,
  defaultTransportDescriptorPath,
  isTailnetHost,
  type ProxyAuthInfo,
  type TransportDescriptor,
  type TransportFailureClass,
} from "./tailnet-transport";

export type HostRouteKind = "tailnet" | "direct" | "loopback";

export type LocalTransportPhase =
  | "ready"
  | "restarting"
  | "tailnet_disabled"
  | "tailnet_not_ready"
  | "unavailable";

export type HostTransportRouteStatus =
  | "connected"
  | "reconnecting"
  | "disconnected"
  | "local_unavailable"
  | "cert_error"
  | "auth_required"
  | "id_conflict";

export interface HostTransportState {
  hostId: string;
  url: string;
  route: HostRouteKind;
  status: HostTransportRouteStatus;
  failureClass?: TransportFailureClass;
  error?: string;
  lastConnectedAt?: number;
  lastErrorAt?: number;
  generation: number;
}

/**
 * Non-secret local transport status snapshot exposed over IPC
 * (`transport:status` / `transport:status-changed`) for both the desktop UI
 * (single local failure reporting) and SHL-234 Settings → Hosts diagnostics.
 *
 * Security invariant: NEVER carries `token`, `username`, or `proxyUrl`.
 */
export interface LocalTransportStatus {
  phase: LocalTransportPhase;
  available: boolean;
  canReachHosts: boolean;
  canReceiveLinks: boolean;
  tailscaleState: string;
  error?: string;
  failureClass?: TransportFailureClass;
  generation: number;
  daemonOrigin?: string;
  pid?: number;
  affectedHostCount: number;
  hosts: Record<string, HostTransportState>;
}

/**
 * Parsed non-secret response from local gridd's
 * `GET /api/tailscale/transport/status`.
 */
export interface TransportDaemonStatusResponse {
  available: boolean;
  protocol?: string;
  ready: boolean;
  canReachHosts: boolean;
  canReceiveLinks: boolean;
  tailscaleState: string;
  error?: string;
}

export type TransportApprovalPurpose = "health_verify" | "host_link";

export interface TransportApproveHttpRequest {
  url: string;
  method: "POST";
  headers: Record<string, string>;
  body: string;
}

export interface TransportStatusHttpRequest {
  url: string;
  method: "GET";
  headers: Record<string, string>;
}

export interface TransportRevokeHttpRequest {
  url: string;
  method: "POST";
  headers: Record<string, string>;
  body: string;
}

/**
 * Resolve the path to `tailnet-transport.json`. Honors
 * `GRID_TAILNET_TRANSPORT_PATH` when set (isolated test rigs) and otherwise
 * uses `defaultTransportDescriptorPath` (`${XDG_STATE_HOME:-~/.local/state}/grid/tailnet-transport.json`).
 */
export function resolveTransportDescriptorPath(
  env: NodeJS.ProcessEnv = process.env,
  home: string = homedir(),
): string {
  const override = env.GRID_TAILNET_TRANSPORT_PATH?.trim();
  if (override && override !== "") return override;
  return defaultTransportDescriptorPath(env, home);
}

/** Optional custom tailnet suffix (`GRID_TAILNET_EXTRA_SUFFIX`) for custom control servers. */
export function resolveExtraTailnetSuffix(env: NodeJS.ProcessEnv = process.env): string {
  return env.GRID_TAILNET_EXTRA_SUFFIX?.trim() ?? "";
}

/**
 * Classify an HTTP(S)/WS(S) URL or origin into its network route kind:
 * - `"loopback"`: localhost / 127.x / ::1 (direct, never proxied)
 * - `"tailnet"`: `*.ts.net` or custom tailnet suffix (must route through local gridd)
 * - `"direct"`: independently reachable HTTPS/HTTP host (direct, never requires local gridd)
 */
export function classifyHostRoute(
  rawUrl: string,
  extraTailnetSuffix: string = "",
): HostRouteKind {
  if (!rawUrl || rawUrl.trim() === "") return "direct";
  if (isLoopbackOrigin(rawUrl)) return "loopback";
  let hostname = "";
  try {
    hostname = new URL(rawUrl).hostname;
  } catch {
    return "direct";
  }
  if (isTailnetHost(hostname, extraTailnetSuffix)) {
    return "tailnet";
  }
  return "direct";
}

/**
 * True when an outbound `http(s)/ws(s)` request targets a tailnet host while
 * local gridd's private transport descriptor is absent. Callers MUST block or
 * fail closed so Electron never silently falls back to OS DNS or system
 * Tailscale.
 */
export function shouldBlockTailnetWithoutTransport(
  targetUrl: string,
  descriptor: TransportDescriptor | null,
  extraTailnetSuffix: string = "",
): boolean {
  if (descriptor !== null) return false;
  let parsed: URL;
  try {
    parsed = new URL(targetUrl);
  } catch {
    return false;
  }
  if (
    parsed.protocol !== "http:" &&
    parsed.protocol !== "https:" &&
    parsed.protocol !== "ws:" &&
    parsed.protocol !== "wss:"
  ) {
    return false;
  }
  return isTailnetHost(parsed.hostname, extraTailnetSuffix);
}

/**
 * Stable identity token for detecting local gridd transport restarts (port,
 * per-boot token, or PID rotation).
 */
export function descriptorIdentity(descriptor: TransportDescriptor | null): string {
  if (descriptor === null) return "";
  return `${descriptor.address}|${descriptor.token}|${descriptor.pid}`;
}

/**
 * Parse `GET <daemonOrigin>/api/tailscale/transport/status` JSON tolerantly.
 */
export function parseTransportDaemonStatus(raw: unknown): TransportDaemonStatusResponse | null {
  if (typeof raw !== "object" || raw === null || Array.isArray(raw)) return null;
  const obj = raw as Record<string, unknown>;
  const available = obj.available === true;
  const ready = obj.ready === true;
  const canReachHosts = obj.can_reach_hosts === true || (ready && obj.can_reach_hosts !== false);
  const canReceiveLinks = obj.can_receive_links === true;
  const tailscaleState =
    typeof obj.tailscale_state === "string" && obj.tailscale_state.trim() !== ""
      ? obj.tailscale_state.trim()
      : ready
        ? "ready"
        : "unknown";
  const protocol = typeof obj.protocol === "string" ? obj.protocol : undefined;
  const error =
    typeof obj.error === "string" && obj.error.trim() !== "" ? obj.error.trim() : undefined;
  return {
    available,
    ...(protocol ? { protocol } : {}),
    ready,
    canReachHosts,
    canReceiveLinks,
    tailscaleState,
    ...(error ? { error } : {}),
  };
}

/**
 * Build the loopback-only HTTP request to query local gridd's non-secret
 * transport status (`GET /api/tailscale/transport/status`).
 */
export function buildTransportStatusRequest(
  descriptor: TransportDescriptor,
): TransportStatusHttpRequest | null {
  if (!descriptor.daemonOrigin) return null;
  return {
    url: `${descriptor.daemonOrigin}/api/tailscale/transport/status`,
    method: "GET",
    headers: {
      Accept: "application/json",
      [GRID_API_VERSION_HEADER]: String(GRID_CLIENT_API_CURRENT),
    },
  };
}

/**
 * Build the loopback-only authenticated HTTP request for bounded temporary
 * destination approval (`POST /api/tailscale/transport/approve`).
 *
 * Intentionally emits NO `Origin`, `Sec-Fetch-*`, or `X-Forwarded-For` headers
 * (which local gridd rejects as browser/guest callers).
 */
export function buildTransportApproveRequest(
  descriptor: TransportDescriptor,
  origin: string,
  purpose: TransportApprovalPurpose = "health_verify",
  ttlSeconds: number = 30,
): TransportApproveHttpRequest | null {
  if (!descriptor.daemonOrigin) return null;
  const boundedTtl = Math.max(5, Math.min(300, Math.trunc(ttlSeconds)));
  return {
    url: `${descriptor.daemonOrigin}/api/tailscale/transport/approve`,
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      Accept: "application/json",
      [GRID_API_VERSION_HEADER]: String(GRID_CLIENT_API_CURRENT),
      [TRANSPORT_TOKEN_HEADER]: descriptor.token,
    },
    body: JSON.stringify({
      origin,
      purpose,
      ttl_seconds: boundedTtl,
    }),
  };
}

/**
 * Build the loopback-only authenticated HTTP request to revoke a temporary
 * approval (`POST /api/tailscale/transport/revoke`).
 */
export function buildTransportRevokeRequest(
  descriptor: TransportDescriptor,
  origin: string,
): TransportRevokeHttpRequest | null {
  if (!descriptor.daemonOrigin) return null;
  return {
    url: `${descriptor.daemonOrigin}/api/tailscale/transport/revoke`,
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      Accept: "application/json",
      [GRID_API_VERSION_HEADER]: String(GRID_CLIENT_API_CURRENT),
      [TRANSPORT_TOKEN_HEADER]: descriptor.token,
    },
    body: JSON.stringify({ origin }),
  };
}

/**
 * Main-process proxy-login gate for Electron's `app.on("login")` and
 * `net.request.on("login")`. Strictly denies untrusted web-tile guests,
 * offline views, non-proxy challenges, and mismatched loopback ports.
 */
export function isAuthorizedTransportLogin(
  authInfo: ProxyAuthInfo,
  descriptor: TransportDescriptor | null,
  caller: {
    isGuest: boolean;
    isMainProcess: boolean;
    hostId: string | null;
    offlineHostId: string;
  },
): { username: string; password: string } | null {
  if (caller.isGuest) return null;
  const isTrusted =
    caller.isMainProcess ||
    (caller.hostId !== null && caller.hostId !== "" && caller.hostId !== caller.offlineHostId);
  return authorizeProxyLogin(authInfo, descriptor, isTrusted);
}

export interface DeriveLocalTransportInput {
  descriptor: TransportDescriptor | null;
  daemonStatus: TransportDaemonStatusResponse | null;
  /** True while main is actively rotating proxies / warming sessions after a restart. */
  restarting: boolean;
  generation: number;
  hosts: readonly { id: string; url: string }[];
  hostStates: ReadonlyMap<string, HostTransportState>;
  extraTailnetSuffix?: string;
}

/**
 * Pure derivation of the single authoritative `LocalTransportStatus` snapshot
 * combining local gridd's descriptor + daemon readiness with per-host route
 * statuses.
 *
 * Invariants:
 *  - Isolated remote-peer outages on one VM NEVER flip `phase` away from
 *    `"ready"` and NEVER affect sibling VMs.
 *  - Direct non-tailnet HTTPS and loopback hosts NEVER enter
 *    `"local_unavailable"` when local gridd stops or restarts.
 *  - When local gridd stops/restarts, `affectedHostCount` counts only tailnet
 *    hosts and reports ONE local connectivity phase rather than N separate
 *    local failures.
 */
export function deriveLocalTransportStatus(
  input: DeriveLocalTransportInput,
): LocalTransportStatus {
  const extraSuffix = input.extraTailnetSuffix ?? "";
  const desc = input.descriptor;
  const ds = input.daemonStatus;

  let phase: LocalTransportPhase;
  let available = false;
  let canReachHosts = false;
  let canReceiveLinks = false;
  let tailscaleState = "off";
  let failureClass: TransportFailureClass | undefined;
  let error: string | undefined;

  if (desc === null) {
    phase = input.restarting ? "restarting" : "unavailable";
    available = false;
    canReachHosts = false;
    canReceiveLinks = false;
    tailscaleState = "unavailable";
    failureClass = "local_transport_unavailable";
    error = input.restarting
      ? "Local Grid tailnet service is restarting — reconnecting tailnet hosts…"
      : "Local Grid tailnet service is not running — start local gridd to reach tailnet hosts.";
  } else if (input.restarting) {
    phase = "restarting";
    available = true;
    canReachHosts = ds?.canReachHosts ?? false;
    canReceiveLinks = ds?.canReceiveLinks ?? false;
    tailscaleState = ds?.tailscaleState ?? "starting";
    error = "Local Grid tailnet service restarted — reconnecting tailnet hosts…";
  } else if (ds !== null) {
    available = ds.available;
    canReachHosts = ds.canReachHosts;
    canReceiveLinks = ds.canReceiveLinks;
    tailscaleState = ds.tailscaleState;

    if (!ds.available) {
      phase = "unavailable";
      failureClass = "local_transport_unavailable";
      error = ds.error ?? "Local Grid private tailnet transport is unavailable.";
    } else if (ds.tailscaleState === "off" || ds.tailscaleState === "disabled") {
      phase = "tailnet_disabled";
      failureClass = "local_tailnet_disabled";
      error = ds.error ?? "Grid Tailscale is disabled on this computer.";
    } else if (!ds.ready || !ds.canReachHosts) {
      phase = "tailnet_not_ready";
      failureClass = "local_tailnet_not_ready";
      error =
        ds.error ??
        `Grid Tailscale is not ready yet (${ds.tailscaleState}). Complete sign-in or wait for connection.`;
    } else {
      phase = "ready";
    }
  } else {
    // Descriptor is present and valid, but no daemon_origin status endpoint was
    // queried (e.g. descriptor without daemon_origin or minimal test transport).
    phase = "ready";
    available = true;
    canReachHosts = true;
    canReceiveLinks = false;
    tailscaleState = "ready";
  }

  const hostsOut: Record<string, HostTransportState> = {};
  let affectedHostCount = 0;

  for (const h of input.hosts) {
    const route = classifyHostRoute(h.url, extraSuffix);
    const prev = input.hostStates.get(h.id);
    if (route === "tailnet") {
      if (phase === "restarting") {
        affectedHostCount += 1;
        hostsOut[h.id] = {
          hostId: h.id,
          url: h.url,
          route,
          status: "reconnecting",
          failureClass: "local_transport_unavailable",
          error: error ?? "Reconnecting through local Grid tailnet service…",
          ...(prev?.lastConnectedAt !== undefined ? { lastConnectedAt: prev.lastConnectedAt } : {}),
          ...(prev?.lastErrorAt !== undefined ? { lastErrorAt: prev.lastErrorAt } : {}),
          generation: input.generation,
        };
      } else if (phase !== "ready") {
        affectedHostCount += 1;
        hostsOut[h.id] = {
          hostId: h.id,
          url: h.url,
          route,
          status: "local_unavailable",
          failureClass,
          error,
          ...(prev?.lastConnectedAt !== undefined ? { lastConnectedAt: prev.lastConnectedAt } : {}),
          ...(prev?.lastErrorAt !== undefined ? { lastErrorAt: prev.lastErrorAt } : {}),
          generation: input.generation,
        };
      } else {
        hostsOut[h.id] = prev
          ? { ...prev, url: h.url, route, generation: input.generation }
          : {
              hostId: h.id,
              url: h.url,
              route,
              status: "connected",
              generation: input.generation,
            };
      }
    } else {
      // Direct independent HTTPS and loopback hosts are completely unaffected by
      // local gridd tailnet transport outages or restarts.
      hostsOut[h.id] = prev
        ? { ...prev, url: h.url, route }
        : {
            hostId: h.id,
            url: h.url,
            route,
            status: "connected",
            generation: 0,
          };
    }
  }

  return {
    phase,
    available,
    canReachHosts,
    canReceiveLinks,
    tailscaleState,
    ...(error ? { error } : {}),
    ...(failureClass ? { failureClass } : {}),
    generation: input.generation,
    ...(desc?.daemonOrigin ? { daemonOrigin: desc.daemonOrigin } : {}),
    ...(desc?.pid ? { pid: desc.pid } : {}),
    affectedHostCount,
    hosts: hostsOut,
  };
}

/**
 * Classify a main-process fetch/probe error string into a structured transport
 * failure code and host status, keeping local transport failures distinct from
 * TLS cert errors and isolated remote peer outages.
 */
export function classifyHostProbeFailure(
  errorText: string,
  route: HostRouteKind,
  descriptorPresent: boolean,
): {
  status: HostTransportRouteStatus;
  failureClass: TransportFailureClass;
  isLocalFailure: boolean;
} {
  const cls = classifyTransportError(errorText);
  if (cls === "tls_certificate_error") {
    return { status: "cert_error", failureClass: cls, isLocalFailure: false };
  }
  if (route === "tailnet") {
    if (!descriptorPresent || cls === "local_transport_unavailable") {
      return {
        status: "local_unavailable",
        failureClass: "local_transport_unavailable",
        isLocalFailure: true,
      };
    }
    if (cls === "local_tailnet_disabled" || cls === "local_tailnet_not_ready") {
      return { status: "local_unavailable", failureClass: cls, isLocalFailure: true };
    }
    if (cls === "destination_not_approved") {
      return { status: "disconnected", failureClass: cls, isLocalFailure: false };
    }
    return {
      status: "disconnected",
      failureClass: cls === "unknown" ? "remote_peer_unreachable" : cls,
      isLocalFailure: false,
    };
  }
  return { status: "disconnected", failureClass: cls, isLocalFailure: false };
}
