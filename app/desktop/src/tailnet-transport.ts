/**
 * Pure (electron-free) client interface and helpers for local gridd's private
 * tailnet transport (`<state>/tailnet-transport.json`, loopback-only
 * authenticated HTTP CONNECT).
 *
 * Designed as the clean boundary consumed by SHL-230 (Electron network routing,
 * IPC, and connection state) and exercised by shared fixtures in
 * `configs/fixtures/tailnet-transport/`.
 */

import { existsSync, readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

export const TRANSPORT_DESCRIPTOR_VERSION = 1;
export const TRANSPORT_PROTOCOL_HTTP_CONNECT = "http-connect";
export const TRANSPORT_TOKEN_HEADER = "X-Grid-Transport-Token";
export const TRANSPORT_DESCRIPTOR_FILENAME = "tailnet-transport.json";

export interface TransportDescriptor {
  version: number;
  protocol: "http-connect";
  address: string;
  proxyUrl: string;
  username: string;
  token: string;
  pid: number;
  daemonOrigin?: string;
  startedAt: string;
  /** Parsed loopback host (`127.0.0.1` or `::1`). */
  host: string;
  /** Parsed ephemeral TCP port. */
  port: number;
}

export interface ProxyAuthInfo {
  isProxy: boolean;
  scheme?: string;
  host: string;
  port: number;
  realm?: string;
}

export type TransportFailureClass =
  | "local_transport_unavailable"
  | "local_tailnet_disabled"
  | "local_tailnet_not_ready"
  | "destination_not_approved"
  | "remote_peer_unreachable"
  | "tls_certificate_error"
  | "unknown";

function isLoopbackIP(host: string): boolean {
  const bare = host.replace(/^\[|\]$/g, "").trim().toLowerCase();
  return bare === "127.0.0.1" || bare === "::1";
}

function parseLoopbackAddress(address: string): { host: string; port: number } | null {
  const trimmed = address.trim();
  if (trimmed === "") return null;
  let host: string;
  let portText: string;
  if (trimmed.startsWith("[")) {
    const close = trimmed.indexOf("]");
    if (close < 0 || trimmed[close + 1] !== ":") return null;
    host = trimmed.slice(1, close);
    portText = trimmed.slice(close + 2);
  } else {
    const colon = trimmed.lastIndexOf(":");
    if (colon < 0) return null;
    host = trimmed.slice(0, colon);
    portText = trimmed.slice(colon + 1);
    if (host.includes(":")) return null;
  }
  if (!isLoopbackIP(host) || !/^\d+$/.test(portText)) return null;
  const port = Number(portText);
  if (!Number.isInteger(port) || port < 1 || port > 65535) return null;
  return { host, port };
}

/**
 * Resolve `<state>/tailnet-transport.json` matching Go's
 * `apphome.TailnetTransportPath()` (`${XDG_STATE_HOME:-~/.local/state}/grid/tailnet-transport.json`).
 */
export function defaultTransportDescriptorPath(
  env: NodeJS.ProcessEnv = process.env,
  home: string = homedir(),
): string {
  const xdgState = env.XDG_STATE_HOME?.trim();
  const stateRoot = xdgState && xdgState !== "" ? xdgState : join(home, ".local", "state");
  return join(stateRoot, "grid", TRANSPORT_DESCRIPTOR_FILENAME);
}

/**
 * Parse and strictly validate a raw `tailnet-transport.json` string.
 * Rejects non-loopback addresses, unsupported versions/protocols, short tokens,
 * and non-loopback daemon origins.
 */
export function parseTransportDescriptor(raw: string): TransportDescriptor {
  let doc: unknown;
  try {
    doc = JSON.parse(raw);
  } catch (err) {
    throw new Error(`invalid transport descriptor JSON: ${String(err)}`);
  }
  if (typeof doc !== "object" || doc === null || Array.isArray(doc)) {
    throw new Error("transport descriptor must be a JSON object");
  }
  const obj = doc as Record<string, unknown>;
  if (obj.version !== TRANSPORT_DESCRIPTOR_VERSION) {
    throw new Error(`unsupported transport descriptor version: ${String(obj.version)}`);
  }
  if (obj.protocol !== TRANSPORT_PROTOCOL_HTTP_CONNECT) {
    throw new Error(`unsupported transport protocol: ${String(obj.protocol)}`);
  }
  if (typeof obj.address !== "string") {
    throw new Error("transport descriptor missing address");
  }
  const parsedAddr = parseLoopbackAddress(obj.address);
  if (!parsedAddr) {
    throw new Error(`transport descriptor address must be loopback host:port, got ${JSON.stringify(obj.address)}`);
  }
  const expectedProxyUrl = `http://${obj.address}`;
  const proxyUrl = typeof obj.proxy_url === "string" && obj.proxy_url.trim() !== "" ? obj.proxy_url.trim() : expectedProxyUrl;
  if (proxyUrl !== expectedProxyUrl) {
    throw new Error(`transport descriptor proxy_url ${JSON.stringify(proxyUrl)} does not match ${expectedProxyUrl}`);
  }
  if (typeof obj.username !== "string" || obj.username.trim() === "") {
    throw new Error("transport descriptor missing username");
  }
  if (typeof obj.token !== "string" || obj.token.trim().length < 32) {
    throw new Error("transport descriptor token must be at least 32 characters");
  }
  const pid = typeof obj.pid === "number" && Number.isInteger(obj.pid) ? obj.pid : 0;
  const startedAt = typeof obj.started_at === "string" ? obj.started_at : "";

  let daemonOrigin: string | undefined;
  if (obj.daemon_origin !== undefined && obj.daemon_origin !== "") {
    if (typeof obj.daemon_origin !== "string") {
      throw new Error("transport descriptor daemon_origin must be a string");
    }
    let parsedDaemon: URL;
    try {
      parsedDaemon = new URL(obj.daemon_origin);
    } catch {
      throw new Error(`invalid daemon_origin: ${obj.daemon_origin}`);
    }
    const dh = parsedDaemon.hostname.toLowerCase();
    if (
      parsedDaemon.protocol !== "http:" ||
      parsedDaemon.username !== "" ||
      parsedDaemon.password !== "" ||
      parsedDaemon.pathname !== "/" ||
      parsedDaemon.search !== "" ||
      parsedDaemon.hash !== "" ||
      (dh !== "localhost" && !isLoopbackIP(dh))
    ) {
      throw new Error(`daemon_origin must be loopback http origin: ${obj.daemon_origin}`);
    }
    daemonOrigin = parsedDaemon.origin;
  }

  return {
    version: TRANSPORT_DESCRIPTOR_VERSION,
    protocol: TRANSPORT_PROTOCOL_HTTP_CONNECT,
    address: obj.address,
    proxyUrl,
    username: obj.username,
    token: obj.token,
    pid,
    daemonOrigin,
    startedAt,
    host: parsedAddr.host,
    port: parsedAddr.port,
  };
}

/**
 * Load and validate `tailnet-transport.json` from disk, returning null when
 * the file does not exist (local gridd not running).
 */
export function loadTransportDescriptor(path: string = defaultTransportDescriptorPath()): TransportDescriptor | null {
  if (!existsSync(path)) return null;
  const raw = readFileSync(path, "utf8");
  return parseTransportDescriptor(raw);
}

const DNS_LABEL_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/;

function isValidFQDN(host: string): boolean {
  const labels = host.split(".");
  if (labels.length < 2) return false;
  for (const label of labels) {
    if (!DNS_LABEL_RE.test(label)) return false;
  }
  const tld = labels[labels.length - 1];
  if (/^\d+$/.test(tld)) return false;
  return true;
}

/**
 * Reports whether `hostname` is a tailnet FQDN (`*.ts.net`, or
 * `*.<extraTailnetSuffix>` for custom control servers). Rejects IP literals,
 * bare suffixes, loopback, and non-tailnet domains.
 */
export function isTailnetHost(hostname: string, extraTailnetSuffix: string = ""): boolean {
  let h = hostname.trim().toLowerCase().replace(/^\[|\]$/g, "");
  if (h.endsWith(".")) h = h.slice(0, -1);
  if (h === "" || !isValidFQDN(h)) return false;
  if (h.endsWith(".ts.net") && h.length > ".ts.net".length) return true;
  const suffix = extraTailnetSuffix.trim().toLowerCase().replace(/^\.+|\.+$/g, "");
  if (suffix !== "" && isValidFQDN(suffix)) {
    const dotSuffix = `.${suffix}`;
    if (h.endsWith(dotSuffix) && h.length > dotSuffix.length) return true;
  }
  return false;
}

/**
 * Per-host Electron session partition for trusted Grid host views.
 * Using one session per host keeps cookies, storage, TLS state, and proxy
 * routing strictly isolated: tailnet hosts use `fixed_servers` through local
 * gridd while direct non-tailnet HTTPS and loopback hosts use `direct`.
 */
export function hostSessionPartitionName(hostId: string): string {
  return `persist:grid-host:${hostId}`;
}

export type TailnetSessionProxyConfig =
  | { mode: "fixed_servers"; proxyRules: string; proxyBypassRules: string }
  | { mode: "direct" };

/**
 * Derive the proven Electron `session.setProxy(...)` configuration for a host
 * session.
 *
 * Why `fixed_servers` per tailnet host session instead of `pac_script` with a
 * `data:` URL:
 *   - Chromium 45's `proxy_resolver.mojom.ProxyResolver` rejects `data:` PAC
 *     scripts under custom `grid-app://` origins with Mojo deserialization
 *     errors.
 *   - `fixed_servers` with `proxyBypassRules: "<local>"` evaluates natively in
 *     Chromium's network service with no V8 ProxyResolver utility process,
 *     routes the tailnet host's HTTPS/WSS/bound-resource traffic through local
 *     gridd's loopback HTTP CONNECT transport, and keeps loopback direct.
 *   - Direct non-tailnet HTTPS hosts and loopback hosts always use `mode: "direct"`.
 */
export function tailnetSessionProxyConfig(
  hostOrigin: string,
  descriptor: TransportDescriptor | null,
  extraTailnetSuffix: string = "",
): TailnetSessionProxyConfig {
  let hostname = "";
  try {
    hostname = new URL(hostOrigin).hostname;
  } catch {
    return { mode: "direct" };
  }
  if (!isTailnetHost(hostname, extraTailnetSuffix) || descriptor === null) {
    return { mode: "direct" };
  }
  return {
    mode: "fixed_servers",
    proxyRules: descriptor.proxyUrl,
    proxyBypassRules: "<local>",
  };
}

/**
 * Pure authorization gate for Electron's `app.on("login")` proxy-auth handler.
 * Returns `{ username, password }` ONLY when:
 *   1. `authInfo.isProxy === true`
 *   2. `authInfo.host` and `authInfo.port` match the active local gridd descriptor
 *   3. `isAuthorizedCaller` is true (e.g. a trusted Grid host view or main-process
 *      request — NEVER an untrusted web-tile guest `webContents`!)
 *
 * Returns `null` otherwise so Electron refuses proxy credentials cleanly.
 */
export function authorizeProxyLogin(
  authInfo: ProxyAuthInfo,
  descriptor: TransportDescriptor | null,
  isAuthorizedCaller: boolean,
): { username: string; password: string } | null {
  if (!isAuthorizedCaller || descriptor === null) return null;
  if (!authInfo.isProxy) return null;
  const reqHost = authInfo.host.trim().toLowerCase().replace(/^\[|\]$/g, "");
  if (reqHost !== descriptor.host.toLowerCase()) return null;
  if (authInfo.port !== descriptor.port) return null;
  return {
    username: descriptor.username,
    password: descriptor.token,
  };
}

/**
 * Classify a Chromium/Node network error string or transport error code into a
 * single UI/recovery category separating local gridd connectivity problems
 * from individual remote host outages.
 */
export function classifyTransportError(errorCodeOrMessage: string): TransportFailureClass {
  const s = errorCodeOrMessage.toLowerCase();
  if (s.includes("transport_unavailable") || s.includes("err_proxy_connection_failed") || s.includes("econnrefused")) {
    return "local_transport_unavailable";
  }
  if (s.includes("tailnet_disabled")) {
    return "local_tailnet_disabled";
  }
  if (s.includes("tailnet_not_ready")) {
    return "local_tailnet_not_ready";
  }
  if (s.includes("destination_not_approved")) {
    return "destination_not_approved";
  }
  if (s.includes("err_cert_") || s.includes("certificate") || s.includes("tls")) {
    return "tls_certificate_error";
  }
  if (s.includes("tailnet_dial_failed") || s.includes("err_tunnel_connection_failed")) {
    return "remote_peer_unreachable";
  }
  return "unknown";
}
