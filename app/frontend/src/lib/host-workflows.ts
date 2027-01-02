/**
 * Pure domain helpers for Grid's two host workflows:
 *   A. Link new host (`https://grid.hexokit.com/link`)
 *   B. Add existing host (HTTPS origin or bare `*.ts.net` name)
 *
 * Also centralizes:
 * - Outbound (`canReachHosts`) vs callback (`canReceiveLinks`) diagnostics
 * - Single-banner local connectivity outage vs individual remote VM outage
 */

import { normalizeRemoteOrigin } from "@/api/client";
import type { TailscaleSignal } from "@/lib/tailscale-signal";

export const GRID_LINK_SCRIPT_URL = "https://grid.hexokit.com/link";
export const LOCAL_GRIDD_INSTALL_COMMAND = "shll install gridd";

const TSNET_SUFFIX = ".ts.net";
const BARE_TSNET_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*\.ts\.net$/i;

/** Mirrors `TransportFailureClass` in `app/desktop/src/tailnet-transport.ts`. */
export type HostTransportFailureClass =
  | "local_transport_unavailable"
  | "local_tailnet_disabled"
  | "local_tailnet_not_ready"
  | "destination_not_approved"
  | "remote_peer_unreachable"
  | "tls_certificate_error"
  | "unknown";

/**
 * Format a verified canonical HTTPS URL into the shortest target accepted by
 * `https://grid.hexokit.com/link` (bare `*.ts.net` when standard port-443
 * HTTPS on Tailscale, otherwise the full origin).
 */
export function formatLinkPeerTarget(canonicalUrl: string): string {
  try {
    const parsed = new URL(canonicalUrl);
    const hostname = parsed.hostname.toLowerCase();
    if (
      parsed.protocol === "https:" &&
      parsed.port === "" &&
      hostname.endsWith(TSNET_SUFFIX) &&
      hostname.length > TSNET_SUFFIX.length
    ) {
      return hostname;
    }
  } catch {
    return canonicalUrl;
  }
  return canonicalUrl;
}

/**
 * Build the single copyable one-command setup string from SHL-233
 * (`https://grid.hexokit.com/link`) using this computer's verified source.
 */
export function buildLinkHostCommand(canonicalUrl: string): string {
  const peerTarget = formatLinkPeerTarget(canonicalUrl.trim());
  return `curl -fsSL ${GRID_LINK_SCRIPT_URL} | sh -s -- ${peerTarget}`;
}

/** True when `raw` is a `*.ts.net` URL or bare `*.ts.net` hostname. */
export function isTailnetHostAddress(raw: string): boolean {
  const trimmed = raw.trim().replace(/\.+$/, "");
  if (!trimmed) return false;
  if (!trimmed.includes("://")) {
    return BARE_TSNET_RE.test(trimmed);
  }
  try {
    const hostname = new URL(trimmed).hostname.toLowerCase();
    return hostname.endsWith(TSNET_SUFFIX) && hostname.length > TSNET_SUFFIX.length;
  } catch {
    return false;
  }
}

/** True when `origin` resolves to loopback (`localhost`, `127.*`, `::1`). */
export function isLoopbackOrigin(origin: string): boolean {
  if (!origin) return false;
  try {
    const h = new URL(origin).hostname.toLowerCase();
    return h === "localhost" || h === "::1" || h === "[::1]" || /^127\.\d+\.\d+\.\d+$/.test(h);
  } catch {
    return false;
  }
}

/**
 * Normalize an **Add existing host** input:
 * - Accepts a bare `*.ts.net` FQDN and expands it to `https://<fqdn>`
 * - Accepts an `https://` origin (or loopback `http://` for local development)
 * - Rejects remote `http://`, embedded credentials, and malformed URLs
 */
export function normalizeAddHostAddress(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) throw new Error("Enter an HTTPS address or *.ts.net tailnet name");

  const bareNoDot = trimmed.replace(/\.+$/, "");
  if (!trimmed.includes("://") && BARE_TSNET_RE.test(bareNoDot)) {
    return `https://${bareNoDot.toLowerCase()}`;
  }

  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error("Enter an https:// URL or bare *.ts.net Tailscale name");
  }
  if (parsed.username !== "" || parsed.password !== "") {
    throw new Error("Host address must not include credentials");
  }
  const hostname = parsed.hostname.toLowerCase();
  const isLoopback =
    hostname === "localhost" ||
    hostname === "::1" ||
    hostname === "[::1]" ||
    /^127\.\d+\.\d+\.\d+$/.test(hostname);
  if (parsed.protocol === "http:" && !isLoopback) {
    throw new Error("Remote hosts must use https:// (or a bare *.ts.net name)");
  }
  return normalizeRemoteOrigin(trimmed);
}

export interface LocalDaemonFacts {
  installed: boolean;
  state?: "running" | "stopped" | "wedged";
  summary?: string;
  recoveryHint?: string;
}

export interface LocalCapabilities {
  canReachHosts: boolean;
  canReceiveLinks: boolean;
  reachLabel: string;
  reachDetail: string;
  receiveLabel: string;
  receiveDetail: string;
}

/**
 * Compute distinct outbound connectivity (`canReachHosts`) and inbound callback
 * readiness (`canReceiveLinks`) diagnostics for **This computer**.
 */
export function deriveLocalCapabilities(
  localDaemon: LocalDaemonFacts | null,
  tailscale: TailscaleSignal | null,
): LocalCapabilities {
  if (localDaemon && !localDaemon.installed) {
    return {
      canReachHosts: false,
      canReceiveLinks: false,
      reachLabel: "Needs local gridd",
      reachDetail: "Install local gridd to reach tailnet hosts. Direct public HTTPS hosts work without it.",
      receiveLabel: "Not ready",
      receiveDetail: "Local gridd and an active HTTPS endpoint are required to receive links.",
    };
  }
  if (localDaemon && localDaemon.state === "stopped") {
    return {
      canReachHosts: false,
      canReceiveLinks: false,
      reachLabel: "Server stopped",
      reachDetail: "Start local gridd to reach tailnet hosts.",
      receiveLabel: "Not ready",
      receiveDetail: "Start local gridd and enable Tailscale to receive callbacks.",
    };
  }
  if (localDaemon && localDaemon.state === "wedged") {
    return {
      canReachHosts: false,
      canReceiveLinks: false,
      reachLabel: "Server not responding",
      reachDetail: "Restart local gridd to restore tailnet connectivity.",
      receiveLabel: "Not ready",
      receiveDetail: "Local gridd must be healthy before this computer can receive links.",
    };
  }
  if (!tailscale || tailscale.state === "off") {
    return {
      canReachHosts: false,
      canReceiveLinks: false,
      reachLabel: "Off",
      reachDetail: "Enable Grid Tailscale for outbound tailnet access (Add existing host).",
      receiveLabel: "Not ready",
      receiveDetail: "Requires an active HTTPS endpoint for automatic callbacks (Link new host).",
    };
  }

  const canReach = tailscale.canReachHosts;
  const canReceive = tailscale.canReceiveLinks && tailscale.canonicalUrl !== "";

  if (canReach && canReceive) {
    return {
      canReachHosts: true,
      canReceiveLinks: true,
      reachLabel: "Ready",
      reachDetail: "Outbound tailnet connections are active.",
      receiveLabel: "Ready",
      receiveDetail: "Verified HTTPS endpoint can accept automatic host links.",
    };
  }

  if (canReach && !canReceive) {
    return {
      canReachHosts: true,
      canReceiveLinks: false,
      reachLabel: "Ready",
      reachDetail: "Signed in and joined tailnet — Add existing host works now.",
      receiveLabel: tailscale.state === "waiting_cert" ? "Waiting for HTTPS cert" : "Not ready",
      receiveDetail:
        tailscale.state === "waiting_cert"
          ? "HTTPS certificate issuance is still in progress before Link new host callbacks can arrive."
          : "An active HTTPS certificate is required before this computer can receive callbacks.",
    };
  }

  let reachLabel = "Not ready";
  let reachDetail = "Finish Tailscale setup to reach tailnet hosts.";
  switch (tailscale.state) {
    case "starting":
      reachLabel = "Starting…";
      reachDetail = "Starting Grid's embedded Tailscale node.";
      break;
    case "needs_login":
      reachLabel = "Sign-in required";
      reachDetail = "Sign in to Tailscale to join your tailnet.";
      break;
    case "needs_approval":
      reachLabel = "Approval required";
      reachDetail = "An admin must approve this device in Tailscale before it can reach peers.";
      break;
    case "tailnet_lock":
      reachLabel = "Tailnet Lock";
      reachDetail = "Sign this node from a trusted device before connecting.";
      break;
    case "error":
      reachLabel = "Error";
      reachDetail = tailscale.error || "Tailscale encountered a connectivity error.";
      break;
  }

  return {
    canReachHosts: false,
    canReceiveLinks: false,
    reachLabel,
    reachDetail,
    receiveLabel: "Not ready",
    receiveDetail: "Login alone is not enough — device approval and HTTPS cert must finish too.",
  };
}

export type LocalOutageKind =
  | "local_gridd_missing"
  | "local_gridd_stopped"
  | "local_gridd_wedged"
  | "local_tailnet_off"
  | "local_tailnet_not_ready"
  | "local_transport_down";

export interface LocalOutageBannerModel {
  kind: LocalOutageKind;
  headline: string;
  detail: string;
  action: "install_gridd" | "start_gridd" | "restart_gridd" | "enable_tailscale" | "setup_tailscale" | "retry";
  actionLabel: string;
}

/**
 * Determine whether current failures represent ONE local connectivity outage
 * (missing/stopped/wedged local gridd, local Tailscale disabled/not ready, or
 * local transport restart) versus an isolated individual remote VM outage
 * (returns `null`).
 */
export function classifyLocalOutage(input: {
  localDaemon: LocalDaemonFacts | null;
  tailscale: TailscaleSignal | null;
  transportAvailable?: boolean | null;
  hasTailnetHosts: boolean;
  failureClasses?: Array<HostTransportFailureClass | undefined>;
}): LocalOutageBannerModel | null {
  const { localDaemon, tailscale, transportAvailable, hasTailnetHosts, failureClasses = [] } = input;
  const hasLocalTransportFailure = failureClasses.some(
    (c) =>
      c === "local_transport_unavailable" ||
      c === "local_tailnet_disabled" ||
      c === "local_tailnet_not_ready",
  );

  if (!hasTailnetHosts && !hasLocalTransportFailure) return null;

  if (localDaemon && !localDaemon.installed) {
    return {
      kind: "local_gridd_missing",
      headline: "Local Grid service is not installed",
      detail:
        "Tailnet hosts require local gridd on this computer. Direct HTTPS hosts remain independently reachable, and saved hosts stay visible for offline edits.",
      action: "install_gridd",
      actionLabel: "Copy install command",
    };
  }

  if (localDaemon && localDaemon.state === "stopped") {
    return {
      kind: "local_gridd_stopped",
      headline: "Local Grid service is stopped",
      detail:
        "Tailnet hosts are disconnected because local gridd is stopped on this computer. Remote work keeps running on each host.",
      action: "start_gridd",
      actionLabel: "Start local server",
    };
  }

  if (localDaemon && localDaemon.state === "wedged") {
    return {
      kind: "local_gridd_wedged",
      headline: "Local Grid service is not responding",
      detail:
        "Restart local gridd to restore tailnet connections. Remote work continues unaffected while reconnecting.",
      action: "restart_gridd",
      actionLabel: "Restart local server",
    };
  }

  if (
    transportAvailable === false ||
    failureClasses.includes("local_transport_unavailable")
  ) {
    return {
      kind: "local_transport_down",
      headline: "Local tailnet connection interrupted",
      detail:
        "Local gridd's tailnet transport is unavailable or restarting. Saved remote hosts stay listed here — retry once the local service is ready.",
      action: "retry",
      actionLabel: "Reconnect hosts",
    };
  }

  if (
    failureClasses.includes("local_tailnet_disabled") ||
    (tailscale !== null && !tailscale.enabled && tailscale.state === "off" && hasTailnetHosts)
  ) {
    return {
      kind: "local_tailnet_off",
      headline: "Grid Tailscale is off on this computer",
      detail:
        "Turn on Grid Tailscale to reach your saved *.ts.net hosts. Saved hosts stay visible as disconnected and never fall back to localhost.",
      action: "enable_tailscale",
      actionLabel: "Set up Grid Tailscale",
    };
  }

  if (
    failureClasses.includes("local_tailnet_not_ready") ||
    (tailscale !== null && !tailscale.canReachHosts && hasTailnetHosts)
  ) {
    return {
      kind: "local_tailnet_not_ready",
      headline: "Grid Tailscale is not ready on this computer",
      detail:
        "Complete Tailscale sign-in or device approval under This computer to reconnect your tailnet hosts.",
      action: "setup_tailscale",
      actionLabel: "Review Tailscale setup",
    };
  }

  return null;
}

/**
 * Default tailnet node name prefix (`grid-`) matching Go's `tailnet.DefaultHostnameFrom`.
 */
export function defaultTailnetNodeName(hostName: string): string {
  const sanitized = hostName
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");
  return sanitized ? `grid-${sanitized}` : "grid-host";
}
