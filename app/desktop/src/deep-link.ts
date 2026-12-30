/**
 * Deep-link parser and host resolver (electron-free).
 *
 * Resolves incoming `grid://` custom-protocol URLs and canonical HTTP(S)
 * workspace/tab/plan/settings URLs into `{ hostId, route }`, enforcing strict
 * route validation (no `//`, no `\`, no `..`, no control characters) and
 * registered-host matching (`findHostByIdentity` for HTTP(S), id/name for
 * `grid://host/<hostNameOrId>/...`).
 */
import { findHostByIdentity, type HostEntry, type HostList } from "./hosts";
import { normalizeStrictOrigin } from "./hosts-yaml";

export interface ResolvedDeepLink {
  hostId: string;
  route: string;
}

const CONTROL_CHARS = /[\u0000-\u001F\u007F]/;
const MAX_DEEP_LINK_LENGTH = 4096;

function isValidSpaPathname(pathname: string): boolean {
  if (pathname === "/") return true;
  const segs = pathname.split("/");
  if (segs[0] !== "") return false;
  for (let i = 1; i < segs.length; i++) {
    if (segs[i] === "" || segs[i] === "." || segs[i] === "..") return false;
  }
  const head = segs[1];
  if (head === "workspace" || head === "grid") {
    return segs.length >= 2 && segs.length <= 4;
  }
  if (head === "plan") {
    return segs.length === 3;
  }
  return false;
}

/**
 * Validate and normalize an SPA route remainder (`pathname + search + hash`).
 * Rejects protocol-relative `//`, backslashes, whitespace/control chars, dot
 * traversal segments, and unknown non-Grid route prefixes.
 */
export function validateSpaDeepLinkRoute(rawRoute: unknown): string | null {
  if (typeof rawRoute !== "string") return null;
  if (rawRoute.length === 0 || rawRoute.length > MAX_DEEP_LINK_LENGTH) return null;
  if (!rawRoute.startsWith("/") || rawRoute.startsWith("//")) return null;
  if (rawRoute.includes("\\") || CONTROL_CHARS.test(rawRoute) || /\s/.test(rawRoute)) {
    return null;
  }

  const rawPathname = rawRoute.split(/[?#]/)[0];
  if (rawPathname.split("/").some((seg) => seg === ".." || seg === ".")) {
    return null;
  }
  try {
    if (decodeURIComponent(rawPathname).includes("\\")) return null;
    if (decodeURIComponent(rawPathname).split("/").some((seg) => seg === ".." || seg === ".")) {
      return null;
    }
  } catch {
    return null;
  }

  let parsed: URL;
  try {
    parsed = new URL(rawRoute, "http://grid.local");
  } catch {
    return null;
  }
  if (parsed.origin !== "http://grid.local") return null;
  if (!isValidSpaPathname(parsed.pathname)) return null;
  return parsed.pathname + parsed.search + parsed.hash;
}

function findHostByNameOrId(list: HostList, hostNameOrId: string): HostEntry | null {
  if (!hostNameOrId) return null;
  let decoded: string;
  try {
    decoded = decodeURIComponent(hostNameOrId);
  } catch {
    return null;
  }
  const byId = list.hosts.find((h) => h.id === decoded);
  if (byId) return byId;
  const exactMatches = list.hosts.filter((h) => h.name === decoded);
  if (exactMatches.length > 0) {
    return exactMatches.find((h) => h.id === list.activeId) ?? exactMatches[0];
  }
  const lower = decoded.toLowerCase();
  const ciMatches = list.hosts.filter((h) => h.name.toLowerCase() === lower);
  return ciMatches.find((h) => h.id === list.activeId) ?? ciMatches[0] ?? null;
}

function resolveHttpDeepLink(rawUrl: string, list: HostList): ResolvedDeepLink | null {
  if (rawUrl.includes("\\") || CONTROL_CHARS.test(rawUrl) || /\s/.test(rawUrl)) return null;
  const norm = normalizeStrictOrigin(rawUrl);
  if (!norm.ok) return null;

  let parsed: URL;
  try {
    parsed = new URL(rawUrl);
  } catch {
    return null;
  }
  if (parsed.username !== "" || parsed.password !== "") return null;

  const host = findHostByIdentity(list, norm.origin);
  if (!host) return null;

  const route = validateSpaDeepLinkRoute(parsed.pathname + parsed.search + parsed.hash);
  if (!route) return null;
  return { hostId: host.id, route };
}

/**
 * Parse a `grid://` or HTTP(S) deep link and resolve it to a registered host
 * and validated SPA route. Returns `null` for unknown schemes, unverified
 * origins, unregistered hosts, or invalid/unsafe route paths.
 */
export function resolveDeepLink(rawUrl: unknown, list: HostList): ResolvedDeepLink | null {
  if (typeof rawUrl !== "string") return null;
  const trimmed = rawUrl.trim();
  if (trimmed === "" || trimmed.length > MAX_DEEP_LINK_LENGTH) return null;
  if (CONTROL_CHARS.test(trimmed) || /\s/.test(trimmed)) return null;

  const lower = trimmed.toLowerCase();
  if (lower.startsWith("http://") || lower.startsWith("https://")) {
    return resolveHttpDeepLink(trimmed, list);
  }
  if (!lower.startsWith("grid://")) {
    return null;
  }

  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return null;
  }
  if (parsed.protocol !== "grid:" || parsed.username !== "" || parsed.password !== "") {
    return null;
  }

  const authority = parsed.hostname.toLowerCase();
  if (authority === "open") {
    const targetUrl = parsed.searchParams.get("url");
    if (!targetUrl) return null;
    const targetLower = targetUrl.trim().toLowerCase();
    if (!targetLower.startsWith("http://") && !targetLower.startsWith("https://")) {
      return null;
    }
    return resolveHttpDeepLink(targetUrl.trim(), list);
  }

  if (authority === "host") {
    // Expect grid://host/<hostNameOrId>[/<spaRoute...>]
    if (trimmed.includes("\\")) return null;
    const rawRest = parsed.pathname.startsWith("/") ? parsed.pathname.slice(1) : parsed.pathname;
    if (rawRest === "") return null;
    const slashIdx = rawRest.indexOf("/");
    const hostToken = slashIdx >= 0 ? rawRest.slice(0, slashIdx) : rawRest;
    const routePath = slashIdx >= 0 ? rawRest.slice(slashIdx) : "/";
    const host = findHostByNameOrId(list, hostToken);
    if (!host) return null;
    const route = validateSpaDeepLinkRoute(routePath + parsed.search + parsed.hash);
    if (!route) return null;
    return { hostId: host.id, route };
  }

  return null;
}

/**
 * Scan process argv (cold start or `second-instance`) for the first deep-link
 * URL (`grid://...` or registered HTTP(S) URL).
 */
export function extractDeepLinkFromArgv(argv: readonly string[]): string | null {
  for (const arg of argv) {
    if (!arg || arg.startsWith("-")) continue;
    const lower = arg.trim().toLowerCase();
    if (lower.startsWith("grid://")) {
      return arg.trim();
    }
  }
  return null;
}
