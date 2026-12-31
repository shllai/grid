/**
 * Deep-link parser and host resolver (electron-free).
 *
 * Resolves incoming `grid://` custom-protocol URLs and canonical HTTPS Tab URLs
 * (`https://<fqdn>[:port]/tab_<12>`) into `{ hostId, route }`, enforcing strict
 * canonical URL validation, zero active-host fallback on unregistered origins,
 * and arbitrary redirect rejection.
 */
import { isCanonicalTabPath, parseCanonicalTabUrl } from "./grid-v2-contract";
import { findHostByIdentity, type HostEntry, type HostList } from "./hosts";
import { normalizeStrictOrigin } from "./hosts-yaml";

export interface ResolvedDeepLink {
  hostId: string;
  route: string;
}

export type DeepLinkOutcome =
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
      rawUrl: string;
      message: string;
    };

const CONTROL_CHARS = /[\u0000-\u001F\u007F]/;
const MAX_DEEP_LINK_LENGTH = 4096;

function isValidSpaPathname(pathname: string): boolean {
  if (pathname === "/") return true;
  if (isCanonicalTabPath(pathname)) return true;
  const segs = pathname.split("/");
  if (segs[0] !== "") return false;
  for (let i = 1; i < segs.length; i++) {
    if (segs[i] === "" || segs[i] === "." || segs[i] === "..") return false;
  }
  const head = segs[1];
  if (head === "workspace") {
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

function resolveHttpDeepLinkOutcome(rawUrl: string, list: HostList): DeepLinkOutcome {
  if (rawUrl.includes("\\") || CONTROL_CHARS.test(rawUrl) || /\s/.test(rawUrl)) {
    return {
      ok: false,
      reason: "invalid_url",
      rawUrl,
      message: "Invalid Grid URL",
    };
  }

  // Strictly match canonical https://<fqdn>[:port]/tab_<12> first.
  const canonicalTab = parseCanonicalTabUrl(rawUrl);
  if (canonicalTab) {
    const host = findHostByIdentity(list, canonicalTab.origin);
    if (!host) {
      return {
        ok: false,
        reason: "unregistered_origin",
        origin: canonicalTab.origin,
        rawUrl,
        message: `Unregistered Grid host origin: ${canonicalTab.origin}`,
      };
    }
    return {
      ok: true,
      kind: "canonical_tab",
      hostId: host.id,
      route: `/${canonicalTab.tab_id}`,
      tabId: canonicalTab.tab_id,
      origin: canonicalTab.origin,
    };
  }

  const norm = normalizeStrictOrigin(rawUrl);
  if (!norm.ok) {
    return {
      ok: false,
      reason: "invalid_url",
      rawUrl,
      message: "Invalid Grid URL",
    };
  }

  let parsed: URL;
  try {
    parsed = new URL(rawUrl);
  } catch {
    return {
      ok: false,
      reason: "invalid_url",
      rawUrl,
      message: "Invalid Grid URL",
    };
  }
  if (parsed.username !== "" || parsed.password !== "") {
    return {
      ok: false,
      reason: "invalid_url",
      rawUrl,
      message: "Credentials are not permitted in Grid URLs",
    };
  }

  const host = findHostByIdentity(list, norm.origin);
  if (!host) {
    return {
      ok: false,
      reason: "unregistered_origin",
      origin: norm.origin,
      rawUrl,
      message: `Unregistered Grid host origin: ${norm.origin}`,
    };
  }

  const route = validateSpaDeepLinkRoute(parsed.pathname + parsed.search + parsed.hash);
  if (!route) {
    return {
      ok: false,
      reason: "unrelated_route",
      origin: norm.origin,
      rawUrl,
      message: `Unsupported route on ${norm.origin}`,
    };
  }
  return {
    ok: true,
    kind: "spa_route",
    hostId: host.id,
    route,
    origin: norm.origin,
  };
}

/**
 * Parse and revalidate a `grid://` deep link or canonical HTTP(S) URL into a
 * discriminated outcome distinguishing valid host targets, unregistered
 * origins, invalid redirect/URL payloads, and unrelated routes.
 */
export function resolveDeepLinkOutcome(rawUrl: unknown, list: HostList): DeepLinkOutcome {
  if (typeof rawUrl !== "string") {
    return {
      ok: false,
      reason: "invalid_url",
      rawUrl: String(rawUrl ?? ""),
      message: "Invalid deep-link payload",
    };
  }
  const trimmed = rawUrl.trim();
  if (trimmed === "" || trimmed.length > MAX_DEEP_LINK_LENGTH) {
    return {
      ok: false,
      reason: "invalid_url",
      rawUrl: trimmed,
      message: "Deep-link URL is empty or exceeds maximum length",
    };
  }
  if (CONTROL_CHARS.test(trimmed) || /\s/.test(trimmed)) {
    return {
      ok: false,
      reason: "invalid_url",
      rawUrl: trimmed,
      message: "Deep-link URL contains invalid whitespace or control characters",
    };
  }

  const lower = trimmed.toLowerCase();
  if (lower.startsWith("http://") || lower.startsWith("https://")) {
    return resolveHttpDeepLinkOutcome(trimmed, list);
  }
  if (!lower.startsWith("grid://")) {
    return {
      ok: false,
      reason: "invalid_url",
      rawUrl: trimmed,
      message: "Unsupported URL scheme",
    };
  }

  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return {
      ok: false,
      reason: "invalid_url",
      rawUrl: trimmed,
      message: "Malformed grid:// deep link",
    };
  }
  if (parsed.protocol !== "grid:" || parsed.username !== "" || parsed.password !== "") {
    return {
      ok: false,
      reason: "invalid_url",
      rawUrl: trimmed,
      message: "Invalid grid:// deep link credentials",
    };
  }

  const authority = parsed.hostname.toLowerCase();
  if (authority === "open") {
    if ((parsed.pathname !== "" && parsed.pathname !== "/") || parsed.hash !== "") {
      return {
        ok: false,
        reason: "invalid_url",
        rawUrl: trimmed,
        message: "grid://open must not carry a path or fragment",
      };
    }
    const keys = [...parsed.searchParams.keys()];
    if (keys.length !== 1 || keys[0] !== "url") {
      return {
        ok: false,
        reason: "invalid_url",
        rawUrl: trimmed,
        message: "grid://open requires exactly one url query parameter",
      };
    }
    const targetUrl = parsed.searchParams.get("url");
    if (!targetUrl) {
      return {
        ok: false,
        reason: "invalid_url",
        rawUrl: trimmed,
        message: "grid://open missing target url parameter",
      };
    }
    const canonical = parseCanonicalTabUrl(targetUrl);
    if (!canonical) {
      return {
        ok: false,
        reason: "invalid_url",
        rawUrl: trimmed,
        message: "grid://open target is not a canonical https://<fqdn>[:port]/tab_<12> URL",
      };
    }
    const host = findHostByIdentity(list, canonical.origin);
    if (!host) {
      return {
        ok: false,
        reason: "unregistered_origin",
        origin: canonical.origin,
        rawUrl: trimmed,
        message: `Unregistered Grid host origin: ${canonical.origin}`,
      };
    }
    return {
      ok: true,
      kind: "canonical_tab",
      hostId: host.id,
      route: `/${canonical.tab_id}`,
      tabId: canonical.tab_id,
      origin: canonical.origin,
    };
  }

  if (authority === "host") {
    // Expect grid://host/<hostNameOrId>[/<spaRoute...>]
    if (trimmed.includes("\\")) {
      return {
        ok: false,
        reason: "invalid_url",
        rawUrl: trimmed,
        message: "Invalid backslash in grid://host deep link",
      };
    }
    const rawRest = parsed.pathname.startsWith("/") ? parsed.pathname.slice(1) : parsed.pathname;
    if (rawRest === "") {
      return {
        ok: false,
        reason: "invalid_url",
        rawUrl: trimmed,
        message: "Missing host identifier in grid://host deep link",
      };
    }
    const slashIdx = rawRest.indexOf("/");
    const hostToken = slashIdx >= 0 ? rawRest.slice(0, slashIdx) : rawRest;
    const routePath = slashIdx >= 0 ? rawRest.slice(slashIdx) : "/";
    const host = findHostByNameOrId(list, hostToken);
    if (!host) {
      return {
        ok: false,
        reason: "unregistered_origin",
        rawUrl: trimmed,
        message: `Unregistered Grid host: ${hostToken}`,
      };
    }
    const route = validateSpaDeepLinkRoute(routePath + parsed.search + parsed.hash);
    if (!route) {
      return {
        ok: false,
        reason: "invalid_url",
        rawUrl: trimmed,
        message: `Invalid route in grid://host deep link`,
      };
    }
    return {
      ok: true,
      kind: "spa_route",
      hostId: host.id,
      route,
    };
  }

  return {
    ok: false,
    reason: "invalid_url",
    rawUrl: trimmed,
    message: `Unsupported grid:// authority: ${authority}`,
  };
}

/**
 * Parse a `grid://` or HTTP(S) deep link and resolve it to a registered host
 * and validated SPA route. Returns `null` for unknown schemes, unverified
 * origins, unregistered hosts, or invalid/unsafe route paths.
 */
export function resolveDeepLink(rawUrl: unknown, list: HostList): ResolvedDeepLink | null {
  const outcome = resolveDeepLinkOutcome(rawUrl, list);
  return outcome.ok ? { hostId: outcome.hostId, route: outcome.route } : null;
}

/**
 * Scan process argv (cold start or `second-instance`) for the first deep-link
 * URL (`grid://...` or canonical `https://<fqdn>[:port]/tab_<12>` URL).
 */
export function extractDeepLinkFromArgv(argv: readonly string[]): string | null {
  for (const arg of argv) {
    if (!arg || arg.startsWith("-")) continue;
    const trimmed = arg.trim();
    const lower = trimmed.toLowerCase();
    if (lower.startsWith("grid://") || parseCanonicalTabUrl(trimmed) !== null) {
      return trimmed;
    }
  }
  return null;
}
