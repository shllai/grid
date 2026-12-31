import { parseCanonicalTabUrl as parseV2CanonicalTabUrl } from "./grid-v2-contract";
import { findHostByIdentity, type HostList } from "./hosts";

/**
 * Window-open policy: what happens when a page in the shell requests a new
 * window (window.open / target="_blank").
 *
 * By default, any http(s) URL goes to the system browser and everything else
 * is dropped. Canonical Grid Pages Tab URLs (`https://<fqdn>[:port]/tab_<12>`)
 * whose origin matches a registered host are additionally parsed and resolved
 * by `parseCanonicalTabUrl` / `resolveHostTabDeeplink` so `main.ts` can route
 * them in-shell via `openHostPath` without touching `shell.openExternal`.
 * Unregistered origins and external websites whose path happens to match
 * `/tab_<12>` return `null` and receive zero Grid privileges.
 *
 * Editor deeplinks (260801-sm6g): a FIXED allowlist of editor URL schemes
 * (`vscode:`, `cursor:`, `windsurf:`) also routes to `shell.openExternal`.
 *
 * Deliberately electron-free (the `hosts.ts` pattern) so the decision is
 * unit-testable under plain `node --test`.
 */

const WHITESPACE_OR_CONTROL = /[\s\x00-\x1f\x7f]/;

export interface ParsedCanonicalTabUrl {
  origin: string;
  tabId: string;
  path: string;
}

/**
 * Parse a canonical Grid Pages Tab URL (`https://<fqdn>[:port]/tab_<12>`)
 * strictly using the shared `grid-v2-contract` parser.
 */
export function parseCanonicalTabUrl(rawUrl: string): ParsedCanonicalTabUrl | null {
  const parsed = parseV2CanonicalTabUrl(rawUrl);
  if (!parsed) return null;
  return {
    origin: parsed.origin,
    tabId: parsed.tab_id,
    path: `/${parsed.tab_id}`,
  };
}

/**
 * Validate `hosts:open-path` IPC path arguments: non-empty relative path
 * starting with `/`, never protocol-relative (`//`), free of whitespace,
 * control characters, backslashes, or `..` traversal segments.
 */
export function validateOpenPath(rawPath: unknown): string | null {
  if (typeof rawPath !== "string") return null;
  if (rawPath === "" || !rawPath.startsWith("/") || rawPath.startsWith("//")) return null;
  if (WHITESPACE_OR_CONTROL.test(rawPath) || rawPath.includes("\\")) return null;

  const rawPathname = rawPath.split(/[?#]/)[0];
  if (rawPathname.split("/").some((seg) => seg === "..")) return null;

  try {
    const parsed = new URL(rawPath, "http://grid.local");
    if (parsed.origin !== "http://grid.local") return null;
  } catch {
    return null;
  }
  return rawPath;
}

/**
 * Match a canonical Tab URL (`https://<fqdn>[:port]/tab_<12>`) strictly against
 * registered hosts by normalized `url` or `canonicalUrl` — never falling back to
 * the active host when the origin is unregistered.
 */
export function resolveHostTabDeeplink(
  url: string,
  list: HostList,
): { hostId: string; path: string; tabId: string; origin: string } | null {
  const parsed = parseCanonicalTabUrl(url);
  if (!parsed) return null;
  const host = findHostByIdentity(list, parsed.origin);
  if (!host) return null;
  return {
    hostId: host.id,
    path: parsed.path,
    tabId: parsed.tabId,
    origin: parsed.origin,
  };
}

/**
 * True when both URLs parse as http(s) and have identical normalized `.href` —
 * the shape of `window.location.reload()` / `webContents.reload()` inside
 * `will-navigate`, which must never be intercepted into a no-op tab deeplink.
 */
export function isSameUrlNavigation(currentUrl: string, targetUrl: string): boolean {
  if (!currentUrl || !targetUrl) return false;
  try {
    const cur = new URL(currentUrl);
    const next = new URL(targetUrl);
    if ((cur.protocol !== "http:" && cur.protocol !== "https:") || cur.protocol !== next.protocol) {
      return false;
    }
    return cur.href === next.href;
  } catch {
    return false;
  }
}

/**
 * True for http/https URLs only. Everything else (file:, grid-app:, smb:,
 * about:blank, garbage) must never reach `shell.openExternal` or guest
 * navigation — passing arbitrary or internal schemes is forbidden.
 */
export function isHttpUrl(url: string): boolean {
  return url.startsWith("http://") || url.startsWith("https://");
}

const EDITOR_DEEPLINK_SCHEMES = ["vscode://", "cursor://", "windsurf://"] as const;

/** True only for allowlisted editor-deeplink URLs (`vscode://…` etc.). */
export function isEditorDeeplink(url: string): boolean {
  return EDITOR_DEEPLINK_SCHEMES.some((scheme) => url.startsWith(scheme));
}

/** Decide a new-window intent: http(s) and allowlisted editor deeplinks open
 *  externally, anything else is dropped. */
export function windowOpenAction(url: string): "open-external" | "deny" {
  return isHttpUrl(url) || isEditorDeeplink(url) ? "open-external" : "deny";
}

/** Guest (web tile) navigation policy: guests browse anywhere http(s) in
 *  place; every other scheme (explicitly including `grid-app:` and `file:`) is
 *  dropped — NOT forwarded to openExternal. */
export function guestNavigationAction(url: string): "allow" | "deny" {
  const lower = url.trim().toLowerCase();
  if (lower.startsWith("grid-app:") || lower.startsWith("file:")) return "deny";
  return isHttpUrl(url) ? "allow" : "deny";
}
