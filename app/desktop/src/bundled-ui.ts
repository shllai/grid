/**
 * Pure (electron-free) helpers for the default packaged React bundle (`grid-app://ui/`).
 *
 * Covers:
 * - Layered activation precedence: CLI (`--bundled-ui` / `--no-bundled-ui`) >
 *   env (`GRID_DESKTOP_BUNDLED_UI`) > desktop pref (`prefs.ui.bundledUi`, default true)
 * - Staged UI directory resolution (`GRID_DESKTOP_UI_DIR` override or `<dir>/ui`)
 * - Strict `grid-app://ui/` static asset & SPA history resolution with path traversal
 *   and symlink-escape containment
 * - Fail-closed `/api/*`, `/ws/*`, `/proxy/*`, `/code/*`, `/present/*`, `/mcp`, and
 *   missing `/assets/*` 404 classification
 * - Authoritative sender-frame & host-binding validation for bundled-mode IPC
 * - Per-view outbound confinement and scoped WebSocket Origin/Sec-Fetch-Site stripping
 */

import { existsSync, realpathSync, statSync } from "node:fs";
import { extname, isAbsolute, join, relative, resolve, sep } from "node:path";
import { isCanonicalTabPath } from "./grid-v2-contract";
import { normalizeStrictOrigin } from "./hosts-yaml";

export const BUNDLED_UI_SCHEME = "grid-app";
export const BUNDLED_UI_HOST = "ui";
export const BUNDLED_UI_ORIGIN = `${BUNDLED_UI_SCHEME}://${BUNDLED_UI_HOST}`;
export const OFFLINE_HOST_ID = "__offline__";
/** Default SPA entry route for offline multi-host shell boot (`0` hosts connected). */
export const OFFLINE_SHELL_ROUTE = "/workspace";

const BLOCKED_VIRTUAL_PREFIXES = [
  "/api",
  "/ws",
  "/proxy",
  "/code",
  "/present",
  "/files",
  "/mcp",
  "/manifest.json",
  "/generated-icons",
] as const;

const MIME_BY_EXT: Readonly<Record<string, string>> = {
  ".html": "text/html; charset=utf-8",
  ".js": "application/javascript; charset=utf-8",
  ".mjs": "application/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".json": "application/json; charset=utf-8",
  ".svg": "image/svg+xml",
  ".png": "image/png",
  ".jpg": "image/jpeg",
  ".jpeg": "image/jpeg",
  ".webp": "image/webp",
  ".ico": "image/x-icon",
  ".woff": "font/woff",
  ".woff2": "font/woff2",
  ".ttf": "font/ttf",
  ".wasm": "application/wasm",
  ".txt": "text/plain; charset=utf-8",
  ".map": "application/json; charset=utf-8",
};

const ASSET_EXTENSION_PATTERN =
  /\.(js|mjs|css|map|json|png|jpg|jpeg|webp|svg|ico|woff|woff2|ttf|wasm|txt|html)$/i;

export type BundledAssetResolution =
  | {
      kind: "file";
      filePath: string;
      mimeType: string;
      isHtml: boolean;
      cacheControl: string;
    }
  | {
      kind: "error";
      status: 404 | 405;
      code: string;
      error: string;
    };

export function parseEnvBoolean(raw: string | undefined): boolean | null {
  if (raw === undefined) return null;
  const trimmed = raw.trim().toLowerCase();
  if (trimmed === "1" || trimmed === "true") return true;
  if (trimmed === "0" || trimmed === "false") return false;
  return null;
}

/**
 * Determine whether bundled-UI mode is requested via precedence:
 *   1. CLI flags (`--bundled-ui` / `--no-bundled-ui`, last flag wins)
 *   2. Env var `GRID_DESKTOP_BUNDLED_UI` (`1|true` / `0|false`)
 *   3. Persisted desktop pref `prefs.ui.bundledUi` (default `true`)
 */
export function resolveBundledUiEnabled(
  argv: readonly string[],
  env: NodeJS.ProcessEnv,
  prefsBundledUi: boolean,
): boolean {
  let cliChoice: boolean | null = null;
  for (const arg of argv) {
    if (arg === "--bundled-ui") cliChoice = true;
    else if (arg === "--no-bundled-ui") cliChoice = false;
  }
  if (cliChoice !== null) return cliChoice;

  const envChoice = parseEnvBoolean(env.GRID_DESKTOP_BUNDLED_UI);
  if (envChoice !== null) return envChoice;

  return Boolean(prefsBundledUi);
}

/**
 * Resolve effective bundled-UI activation taking bundle presence into account:
 * when `dist/ui/index.html` is absent and bundled mode was NOT explicitly forced
 * via `--bundled-ui` or `GRID_DESKTOP_BUNDLED_UI=1`, degrade gracefully to
 * viewer mode rather than crashing.
 */
export function resolveEffectiveBundledUi(
  argv: readonly string[],
  env: NodeJS.ProcessEnv,
  prefsBundledUi: boolean,
  hasStagedBundle: boolean,
): { enabled: boolean; explicitForce: boolean } {
  let cliChoice: boolean | null = null;
  for (const arg of argv) {
    if (arg === "--bundled-ui") cliChoice = true;
    else if (arg === "--no-bundled-ui") cliChoice = false;
  }
  const envChoice = parseEnvBoolean(env.GRID_DESKTOP_BUNDLED_UI);
  const explicitChoice = cliChoice !== null ? cliChoice : envChoice;
  if (explicitChoice !== null) {
    return { enabled: explicitChoice, explicitForce: explicitChoice };
  }
  if (!hasStagedBundle) {
    return { enabled: false, explicitForce: false };
  }
  return { enabled: Boolean(prefsBundledUi), explicitForce: false };
}

/**
 * Resolve the directory holding the staged React bundle (`index.html` + `assets/`).
 * Honors `GRID_DESKTOP_UI_DIR` when non-empty; otherwise `<baseDir>/ui`.
 */
export function resolveBundledUiDir(
  baseDir: string,
  env: NodeJS.ProcessEnv = process.env,
): string {
  const override = env.GRID_DESKTOP_UI_DIR?.trim();
  if (override) return resolve(override);
  return join(baseDir, "ui");
}

export function hasBundledUiIndex(
  uiDir: string,
  exists: (p: string) => boolean = existsSync,
): boolean {
  return exists(join(uiDir, "index.html"));
}

export function bundledUiRouteUrl(route: string = "/"): string {
  if (!route || route === "/") return `${BUNDLED_UI_ORIGIN}/`;
  const normalized = route.startsWith("/") ? route : `/${route}`;
  return `${BUNDLED_UI_ORIGIN}${normalized}`;
}

/**
 * Resolve the initial `grid-app://ui/` URL for an offline (`OFFLINE_HOST_ID`)
 * shell view so the bundled renderer boots directly into `/workspace` (the
 * live multi-host shell) while preserving explicit query params or sub-routes.
 */
export function bundledOfflineRouteUrl(route?: string): string {
  if (!route || route === "/") return bundledUiRouteUrl(OFFLINE_SHELL_ROUTE);
  if (route.startsWith("/?")) return `${BUNDLED_UI_ORIGIN}${OFFLINE_SHELL_ROUTE}${route.slice(1)}`;
  if (route.startsWith("?")) return `${BUNDLED_UI_ORIGIN}${OFFLINE_SHELL_ROUTE}${route}`;
  return bundledUiRouteUrl(route);
}

export function isBundledUiOrigin(rawUrl: string): boolean {
  try {
    const parsed = new URL(rawUrl);
    return (
      parsed.protocol === `${BUNDLED_UI_SCHEME}:` &&
      parsed.hostname === BUNDLED_UI_HOST &&
      parsed.port === "" &&
      parsed.username === "" &&
      parsed.password === ""
    );
  } catch {
    return false;
  }
}

export function isBundledUiMainFrame(senderFrameUrl: string, isMainFrame: boolean): boolean {
  return isMainFrame && isBundledUiOrigin(senderFrameUrl);
}

export interface BundledUiCspOptions {
  /** Allow `http:`/`https:` subframes on bound host views (strictly confined
   *  to the view's bound host origin in `webRequest.onBeforeRequest`). */
  allowHostFrames?: boolean;
}

/**
 * Strict CSP header for the packaged `grid-app://ui/` document.
 * Scripts are locked to `'self'` (no `unsafe-eval`, no inline script execution);
 * `connect-src` allows `http:`/`https:`/`ws:`/`wss:` for direct host traffic
 * (further confined per-view by main's `webRequest` filter).
 * Offline views keep `frame-src 'none'`; bound host views allow `http:`/`https:`
 * frames so `/code/`, `/present/`, `/files/`, and `/proxy/` iframes load from
 * the bound host while `webRequest.onBeforeRequest` enforces per-view origin confinement.
 */
export function bundledUiCspHeader(opts: BundledUiCspOptions = {}): string {
  const frameSrc = opts.allowHostFrames ? "frame-src http: https:" : "frame-src 'none'";
  return [
    "default-src 'self'",
    "script-src 'self'",
    "style-src 'self' 'unsafe-inline'",
    "img-src 'self' data: blob: http: https:",
    "font-src 'self' data:",
    "connect-src 'self' http: https: ws: wss:",
    frameSrc,
    "object-src 'none'",
    "base-uri 'self'",
  ].join("; ");
}

export function contentTypeForPath(filePath: string): string {
  const ext = extname(filePath).toLowerCase();
  return MIME_BY_EXT[ext] ?? "application/octet-stream";
}

const SPA_ROUTE_PREFIXES = [
  "/workspace",
  "/grid",
  "/plan",
  "/__controls",
  "/__grid-terminal",
] as const;

function isSpaHistoryRoute(pathname: string): boolean {
  if (pathname === "/") return true;
  if (isCanonicalTabPath(pathname)) return true;
  return SPA_ROUTE_PREFIXES.some(
    (prefix) => pathname === prefix || pathname.startsWith(`${prefix}/`),
  );
}
function isBlockedVirtualPath(pathname: string): boolean {
  return BLOCKED_VIRTUAL_PREFIXES.some(
    (prefix) => pathname === prefix || pathname.startsWith(`${prefix}/`),
  );
}

function hasUnsafeRawPathSegments(rawUrl: string): boolean {
  if (rawUrl.includes("\0") || rawUrl.includes("\\")) return true;
  const schemeIdx = rawUrl.indexOf("://");
  if (schemeIdx < 0) return true;
  const afterScheme = rawUrl.slice(schemeIdx + 3);
  const pathStart = afterScheme.search(/[/?#]/);
  if (pathStart < 0) return false;
  const rawPathAndRest = afterScheme.slice(pathStart);
  const rawPath = rawPathAndRest.split(/[?#]/)[0];
  let decoded = rawPath;
  try {
    decoded = decodeURIComponent(rawPath);
  } catch {
    return true;
  }
  if (decoded.includes("\0") || decoded.includes("\\")) return true;
  for (const segment of rawPath.split("/")) {
    if (segment === "..") return true;
  }
  for (const segment of decoded.split("/")) {
    if (segment === "..") return true;
  }
  return false;
}

function isContainedRealFile(realRoot: string, candidatePath: string): string | null {
  let realCandidate: string;
  try {
    const st = statSync(candidatePath);
    if (!st.isFile()) return null;
    realCandidate = realpathSync(candidatePath);
  } catch {
    return null;
  }
  const rel = relative(realRoot, realCandidate);
  if (rel === "" || rel.startsWith("..") || isAbsolute(rel)) return null;
  return realCandidate;
}

/**
 * Resolve a `grid-app://ui/...` request strictly within `uiRoot`.
 * Never falls back to `index.html` for `/api/*`, `/ws/*`, `/proxy/*`,
 * `/code/*`, `/present/*`, `/mcp`, `/assets/*`, missing asset extensions,
 * or path-traversal attempts.
 */
export function resolveBundledAssetRequest(
  uiRoot: string,
  rawUrl: string,
  method: string = "GET",
): BundledAssetResolution {
  const upperMethod = method.toUpperCase();
  if (upperMethod !== "GET" && upperMethod !== "HEAD") {
    return {
      kind: "error",
      status: 405,
      code: "method_not_allowed",
      error: `Method ${upperMethod} is not allowed on ${BUNDLED_UI_ORIGIN}`,
    };
  }

  if (hasUnsafeRawPathSegments(rawUrl)) {
    return {
      kind: "error",
      status: 404,
      code: "not_found",
      error: "Invalid bundled UI path",
    };
  }

  let parsed: URL;
  try {
    parsed = new URL(rawUrl);
  } catch {
    return { kind: "error", status: 404, code: "not_found", error: "Malformed URL" };
  }

  if (
    parsed.protocol !== `${BUNDLED_UI_SCHEME}:` ||
    parsed.hostname !== BUNDLED_UI_HOST ||
    parsed.port !== "" ||
    parsed.username !== "" ||
    parsed.password !== ""
  ) {
    return { kind: "error", status: 404, code: "not_found", error: "Unknown bundled UI origin" };
  }

  let realRoot: string;
  try {
    realRoot = realpathSync(uiRoot);
  } catch {
    return { kind: "error", status: 404, code: "bundle_missing", error: "Bundled UI root missing" };
  }

  let pathname: string;
  try {
    pathname = decodeURIComponent(parsed.pathname);
  } catch {
    return { kind: "error", status: 404, code: "not_found", error: "Invalid path encoding" };
  }

  if (isBlockedVirtualPath(pathname)) {
    return {
      kind: "error",
      status: 404,
      code: "not_found",
      error: `Endpoint ${pathname} requires a connected Grid host`,
    };
  }

  const serveFile = (realFile: string): BundledAssetResolution => {
    const mimeType = contentTypeForPath(realFile);
    const isHtml = extname(realFile).toLowerCase() === ".html";
    const cacheControl =
      !isHtml && pathname.startsWith("/assets/")
        ? "public, max-age=31536000, immutable"
        : "no-store";
    return { kind: "file", filePath: realFile, mimeType, isHtml, cacheControl };
  };

  if (pathname === "/" || pathname === "/index.html") {
    const indexReal = isContainedRealFile(realRoot, join(realRoot, "index.html"));
    if (!indexReal) {
      return { kind: "error", status: 404, code: "bundle_missing", error: "index.html not found" };
    }
    return serveFile(indexReal);
  }

  const cleanRel = pathname.replace(/^\/+/, "");
  const segments = cleanRel.split("/").filter((s) => s.length > 0);
  if (segments.some((s) => s === "." || s === ".." || s.includes(sep))) {
    return { kind: "error", status: 404, code: "not_found", error: "Invalid path segment" };
  }

  const candidate = resolve(realRoot, ...segments);
  const directReal = isContainedRealFile(realRoot, candidate);
  if (directReal) {
    return serveFile(directReal);
  }

  if (pathname.startsWith("/assets/") || ASSET_EXTENSION_PATTERN.test(pathname) || !isSpaHistoryRoute(pathname)) {
    return {
      kind: "error",
      status: 404,
      code: "not_found",
      error: `Bundled asset not found: ${pathname}`,
    };
  }

  const fallbackIndex = isContainedRealFile(realRoot, join(realRoot, "index.html"));
  if (!fallbackIndex) {
    return { kind: "error", status: 404, code: "bundle_missing", error: "index.html not found" };
  }
  return serveFile(fallbackIndex);
}

export type HostBindingValidation =
  | { ok: true; hostId: string }
  | { ok: false; error: string };

/**
 * Validate a privileged IPC call's host binding against the sender view's
 * authoritative `hostId` from the main-process view registry.
 *
 * - Offline views (`__offline__`) are permitted only when `allowOffline: true`
 *   (e.g. `hosts:list`, `hosts:probe`, `prefs:*`, `servers:list`).
 * - When `requireExplicitHostId` is true (bundled mode on host-scoped IPC),
 *   the caller must supply `payloadHostId === viewHostId`.
 */
export function validateBundledHostBinding(
  viewHostId: string | null,
  payloadHostId: unknown,
  opts: { allowOffline?: boolean; requireExplicitHostId?: boolean } = {},
): HostBindingValidation {
  if (viewHostId === null || viewHostId === "") {
    return { ok: false, error: "host binding missing for sender view" };
  }
  if (viewHostId === OFFLINE_HOST_ID) {
    if (!opts.allowOffline) {
      return { ok: false, error: "offline view cannot perform host-scoped action" };
    }
    return { ok: true, hostId: OFFLINE_HOST_ID };
  }
  if (payloadHostId !== undefined) {
    if (typeof payloadHostId !== "string" || payloadHostId !== viewHostId) {
      return { ok: false, error: "host binding mismatch" };
    }
  } else if (opts.requireExplicitHostId) {
    return { ok: false, error: "host binding mismatch: hostId required" };
  }
  return { ok: true, hostId: viewHostId };
}

function toHttpOrigin(rawUrl: string): string | null {
  try {
    const parsed = new URL(rawUrl);
    let mapped = rawUrl;
    if (parsed.protocol === "ws:") mapped = `http://${rawUrl.slice("ws://".length)}`;
    else if (parsed.protocol === "wss:") mapped = `https://${rawUrl.slice("wss://".length)}`;
    else if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return null;
    const norm = normalizeStrictOrigin(mapped);
    return norm.ok ? norm.origin : null;
  } catch {
    return null;
  }
}

function isOriginAllowedForView(
  targetHttpOrigin: string,
  boundHostOrigin: string | null,
  boundCanonicalUrl?: string | null,
): boolean {
  if (!boundHostOrigin) return false;
  const normBound = toHttpOrigin(boundHostOrigin);
  if (normBound && targetHttpOrigin === normBound) return true;
  if (boundCanonicalUrl) {
    const normCanonical = toHttpOrigin(boundCanonicalUrl);
    if (normCanonical && targetHttpOrigin === normCanonical) return true;
  }
  return false;
}

/**
 * Confinement policy for outbound requests issued by a bundled-UI host view:
 * allows `grid-app://ui/*`, internal `data:`/`blob:`/`devtools:` schemes, and
 * `http(s)/ws(s)` requests strictly targeting THIS view's bound host origin
 * (or its canonical URL). Blocks requests to other hosts or offline network leaks.
 */
export function isAllowedBundledOutboundUrl(
  targetUrl: string,
  boundHostOrigin: string | null,
  boundCanonicalUrl?: string | null,
): boolean {
  let parsed: URL;
  try {
    parsed = new URL(targetUrl);
  } catch {
    return false;
  }
  if (parsed.protocol === `${BUNDLED_UI_SCHEME}:`) {
    return isBundledUiOrigin(targetUrl);
  }
  if (parsed.protocol === "data:" || parsed.protocol === "blob:" || parsed.protocol === "devtools:") {
    return true;
  }
  if (
    parsed.protocol === "http:" ||
    parsed.protocol === "https:" ||
    parsed.protocol === "ws:" ||
    parsed.protocol === "wss:"
  ) {
    const targetOrigin = toHttpOrigin(targetUrl);
    if (!targetOrigin) return false;
    return isOriginAllowedForView(targetOrigin, boundHostOrigin, boundCanonicalUrl);
  }
  return false;
}

const SCOPED_WS_EXACT_PATHS = new Set<string>([
  "/ws/state",
  "/ws/grid/terminals",
  "/ws/terminals",
]);

/**
 * True strictly for WebSocket upgrade requests from a bound bundled-UI view
 * targeting THAT view's bound host on `/ws/state`, `/ws/grid/terminals`,
 * `/ws/terminals`, or `/ws/gui/*` (never `/ws/tunnel`).
 */
export function shouldStripBundledWsHeaders(
  targetUrl: string,
  boundHostOrigin: string | null,
  boundCanonicalUrl?: string | null,
): boolean {
  let parsed: URL;
  try {
    parsed = new URL(targetUrl);
  } catch {
    return false;
  }
  if (parsed.protocol !== "ws:" && parsed.protocol !== "wss:") return false;
  const targetOrigin = toHttpOrigin(targetUrl);
  if (!targetOrigin) return false;
  if (!isOriginAllowedForView(targetOrigin, boundHostOrigin, boundCanonicalUrl)) return false;

  const pathname = parsed.pathname;
  if (pathname === "/ws/tunnel" || pathname.startsWith("/ws/tunnel/")) return false;
  if (SCOPED_WS_EXACT_PATHS.has(pathname)) return true;
  return pathname === "/ws/gui" || pathname.startsWith("/ws/gui/");
}

/**
 * True strictly when an outgoing HTTP/WS request from a bound bundled-UI view
 * targets THAT view's bound host origin (or canonical URL). Used to attach
 * in-memory `Authorization: Bearer` headers without ever leaking tokens to
 * `grid-app://`, other hosts, or web-tile guest partitions.
 */
export function isBoundHostAuthTarget(
  targetUrl: string,
  boundHostOrigin: string | null,
  boundCanonicalUrl?: string | null,
): boolean {
  if (!boundHostOrigin) return false;
  const targetOrigin = toHttpOrigin(targetUrl);
  if (!targetOrigin) return false;
  return isOriginAllowedForView(targetOrigin, boundHostOrigin, boundCanonicalUrl);
}
