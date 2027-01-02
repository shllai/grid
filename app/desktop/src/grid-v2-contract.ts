/**
 * Pure (electron-free) Grid Pages API v2 contract constants, types, ID/address
 * validators, and version negotiation for the Electron desktop shell.
 *
 * Mirrors `app/backend/internal/gridv2/` and `app/frontend/src/types/grid-v2.ts`
 * and is verified against `configs/fixtures/grid-v2/`.
 */

export const GRID_V2_API_VERSION = 2;
export const GRID_V2_API_MIN = 2;
export const GRID_V2_API_MAX = 2;
export const GRID_V2_SCHEMA_VERSION = 3;
export const GRID_V2_API_VERSION_HEADER = "X-Grid-Api-Version";

export const GRID_V2_PUBLIC_ID_ALPHABET = "0123456789abcdefghjkmnpqrstvwxyz";
export const GRID_V2_PUBLIC_ID_BODY_LEN = 12;

export type PublicIdKind = "host" | "page" | "tab";
export type TabKind = "terminal" | "webview" | "plan" | "settings";
export type OperatorRoleV2 = "plan" | "host";
export type SplitDir = "h" | "v";
export type SplitSide = "before" | "after";
export type TabPlacementMode = "solo" | "top_left" | "focused" | "tab_pane";
export type TabMoveMode = "new_page" | "page_top_left" | "tab_pane" | "split_tab";

export type GridV2ErrorCode =
  | "invalid_request"
  | "invalid_api_version"
  | "unauthorized"
  | "not_found"
  | "rev_conflict"
  | "idempotency_conflict"
  | "active_work_confirmation_required"
  | "plan_already_bound"
  | "stale_target"
  | "cross_host_move_forbidden"
  | "foreign_tab"
  | "incompatible_api_version"
  | "incompatible_schema_version"
  | "store_corrupt"
  | "id_reservation_exhausted"
  | "engine_unavailable";

export const GRID_V2_ERROR_STATUS: Readonly<Record<GridV2ErrorCode, number>> = {
  invalid_request: 400,
  invalid_api_version: 400,
  unauthorized: 401,
  not_found: 404,
  rev_conflict: 409,
  idempotency_conflict: 409,
  active_work_confirmation_required: 409,
  plan_already_bound: 409,
  stale_target: 409,
  cross_host_move_forbidden: 422,
  foreign_tab: 422,
  incompatible_api_version: 426,
  incompatible_schema_version: 426,
  store_corrupt: 500,
  id_reservation_exhausted: 500,
  engine_unavailable: 503,
};

export interface HealthApiVersionV2 {
  current: number;
  min: number;
  max: number;
  header: string;
}

export interface TabAddress {
  tab_id: string;
  canonical_url?: string;
}

export interface GridV2ApiError {
  code: GridV2ErrorCode;
  error: string;
  current_rev?: number;
  api?: HealthApiVersionV2;
  client_api_version?: number;
  stored_schema_version?: number;
  supported_schema_version?: number;
  host_id?: string;
  target_host_id?: string;
  op_id?: string;
  tab_id?: string;
  plan_key?: string;
  path?: string;
  retired?: boolean;
}

export const GRID_V2_PATHS = {
  health: "/api/health",
  workspace: "/api/grid/workspace",
  workspaceUpdate: "/api/grid/workspace/update",
  workspaceSelect: "/api/grid/workspace/select",
  workspaceOperator: "/api/grid/workspace/operator",
  resolve: "/api/grid/resolve",
  opLookup: (opId: string) => `/api/grid/ops/${encodeURIComponent(opId)}`,
  pages: "/api/grid/pages",
  pagesOrder: "/api/grid/pages/order",
  pageUpdate: (pageId: string) => `/api/grid/pages/${encodeURIComponent(pageId)}/update`,
  pageLayoutWeights: (pageId: string) => `/api/grid/pages/${encodeURIComponent(pageId)}/layout/weights`,
  pageClose: (pageId: string) => `/api/grid/pages/${encodeURIComponent(pageId)}/close`,
  tabs: "/api/grid/tabs",
  tabGet: (tabId: string) => `/api/grid/tabs/${encodeURIComponent(tabId)}`,
  tabUpdate: (tabId: string) => `/api/grid/tabs/${encodeURIComponent(tabId)}/update`,
  tabSplit: (tabId: string) => `/api/grid/tabs/${encodeURIComponent(tabId)}/split`,
  tabMove: (tabId: string) => `/api/grid/tabs/${encodeURIComponent(tabId)}/move`,
  tabClose: (tabId: string) => `/api/grid/tabs/${encodeURIComponent(tabId)}/close`,
  tabRespawn: (tabId: string) => `/api/grid/tabs/${encodeURIComponent(tabId)}/respawn`,
  planBindings: "/api/grid/plan-bindings",
  planBindingsBind: "/api/grid/plan-bindings/bind",
  planBindingsUnbind: "/api/grid/plan-bindings/unbind",
  planBindingsOperator: "/api/grid/plan-bindings/operator",
} as const;

const HOST_ID_RE = /^host_[0123456789abcdefghjkmnpqrstvwxyz]{12}$/;
const PAGE_ID_RE = /^pg_[0123456789abcdefghjkmnpqrstvwxyz]{12}$/;
const TAB_ID_RE = /^tab_[0123456789abcdefghjkmnpqrstvwxyz]{12}$/;
const PANE_ID_RE = /^pane_[0-7][0123456789ABCDEFGHJKMNPQRSTVWXYZ]{25}$/;
const OP_ID_RE = /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/;
const ORG_SLUG_RE = /^[a-z0-9][a-z0-9-]{0,62}$/;
const PROJECT_SLUG_RE = /^[A-Za-z0-9-]{1,64}$/;
const IPV4_RE = /^\d{1,3}(\.\d{1,3}){3}$/;
const DNS_LABEL_RE = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
const ALL_DIGITS_RE = /^\d+$/;

function hasUnsafePathOrControl(s: string): boolean {
  if (s.includes("..") || s.includes("/") || s.includes("\\") || s.includes("\0")) {
    return true;
  }
  for (let i = 0; i < s.length; i++) {
    const code = s.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) return true;
  }
  return false;
}

export function isValidPublicId(kind: PublicIdKind, id: string): boolean {
  if (hasUnsafePathOrControl(id)) return false;
  switch (kind) {
    case "host":
      return HOST_ID_RE.test(id);
    case "page":
      return PAGE_ID_RE.test(id);
    case "tab":
      return TAB_ID_RE.test(id);
  }
}

export function isValidPaneId(id: string): boolean {
  return !hasUnsafePathOrControl(id) && PANE_ID_RE.test(id);
}

export function isValidOpId(opId: string): boolean {
  return !hasUnsafePathOrControl(opId) && OP_ID_RE.test(opId);
}

export function isValidPlanKey(key: string): boolean {
  const idx = key.indexOf(":");
  if (idx <= 0 || key.indexOf(":", idx + 1) !== -1) return false;
  return ORG_SLUG_RE.test(key.slice(0, idx)) && PROJECT_SLUG_RE.test(key.slice(idx + 1));
}

export function isCanonicalTabPath(path: string): boolean {
  return path.startsWith("/") && isValidPublicId("tab", path.slice(1));
}

function isValidFqdn(host: string): boolean {
  if (host.length === 0 || host.length > 253) return false;
  if (host.startsWith(".") || host.endsWith(".")) return false;
  if (IPV4_RE.test(host) || host.includes(":")) return false;
  const labels = host.split(".");
  if (labels.length < 2) return false;
  for (const label of labels) {
    if (!DNS_LABEL_RE.test(label)) return false;
  }
  if (ALL_DIGITS_RE.test(labels[labels.length - 1])) return false;
  return true;
}

export function validateHttpsFqdnOrigin(rawOrigin: string): string | null {
  if (!rawOrigin || rawOrigin !== rawOrigin.trim()) return null;
  if (rawOrigin.includes("?") || rawOrigin.includes("#") || rawOrigin.includes("@")) return null;
  for (let i = 0; i < rawOrigin.length; i++) {
    const c = rawOrigin.charCodeAt(i);
    if (c <= 0x20 || c >= 0x7f) return null;
  }
  const lowerScheme = rawOrigin.slice(0, 8).toLowerCase();
  if (lowerScheme !== "https://") return null;

  const afterScheme = rawOrigin.slice(8);
  if (!afterScheme || afterScheme.includes("/") || afterScheme.includes("\\")) return null;
  if (afterScheme.includes("[") || afterScheme.includes("]")) return null;

  let u: URL;
  try {
    u = new URL(rawOrigin);
  } catch {
    return null;
  }
  if (u.protocol !== "https:" || u.username !== "" || u.password !== "") return null;
  if (u.pathname !== "/" && u.pathname !== "") return null;
  if (u.search !== "" || u.hash !== "") return null;

  const colonIdx = afterScheme.indexOf(":");
  const rawHost = (colonIdx === -1 ? afterScheme : afterScheme.slice(0, colonIdx)).toLowerCase();
  const rawPort = colonIdx === -1 ? "" : afterScheme.slice(colonIdx + 1);

  if (!isValidFqdn(rawHost)) return null;
  let normPort = "";
  if (colonIdx !== -1) {
    if (!ALL_DIGITS_RE.test(rawPort) || (rawPort.length > 1 && rawPort.startsWith("0"))) {
      return null;
    }
    const portNum = Number(rawPort);
    if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
      return null;
    }
    if (portNum !== 443) {
      normPort = `:${portNum}`;
    }
  }
  return `https://${rawHost}${normPort}`;
}

export function formatTabAddress(registeredHttpsOrigin: string, tabId: string): TabAddress | null {
  if (!isValidPublicId("tab", tabId)) return null;
  if (registeredHttpsOrigin === "") {
    return { tab_id: tabId };
  }
  const normOrigin = validateHttpsFqdnOrigin(registeredHttpsOrigin);
  if (!normOrigin) return null;
  return {
    tab_id: tabId,
    canonical_url: `${normOrigin}/${tabId}`,
  };
}

export function parseCanonicalTabUrl(
  rawUrl: string,
): { origin: string; tab_id: string } | null {
  if (!rawUrl || rawUrl !== rawUrl.trim()) return null;
  if (rawUrl.includes("?") || rawUrl.includes("#")) return null;
  for (let i = 0; i < rawUrl.length; i++) {
    const c = rawUrl.charCodeAt(i);
    if (c <= 0x20 || c >= 0x7f) return null;
  }
  if (!rawUrl.startsWith("https://")) return null;

  let u: URL;
  try {
    u = new URL(rawUrl);
  } catch {
    return null;
  }
  if (u.protocol !== "https:" || u.username !== "" || u.password !== "") return null;
  if (u.search !== "" || u.hash !== "") return null;
  if (!isCanonicalTabPath(u.pathname)) return null;

  const afterScheme = rawUrl.slice("https://".length);
  const slashIdx = afterScheme.indexOf("/");
  if (slashIdx <= 0) return null;
  const rawHostPort = afterScheme.slice(0, slashIdx);
  if (rawHostPort.includes("[") || rawHostPort.includes("]")) return null;

  const colonIdx = rawHostPort.indexOf(":");
  const rawHost = colonIdx === -1 ? rawHostPort : rawHostPort.slice(0, colonIdx);
  const rawPort = colonIdx === -1 ? "" : rawHostPort.slice(colonIdx + 1);

  if (rawHost !== rawHost.toLowerCase() || !isValidFqdn(rawHost)) return null;
  if (colonIdx !== -1) {
    if (!ALL_DIGITS_RE.test(rawPort) || (rawPort.length > 1 && rawPort.startsWith("0"))) {
      return null;
    }
    const portNum = Number(rawPort);
    if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535 || portNum === 443) {
      return null;
    }
  }

  const origin = rawPort ? `https://${rawHost}:${rawPort}` : `https://${rawHost}`;
  const tab_id = u.pathname.slice(1);
  if (rawUrl !== `${origin}/${tab_id}`) return null;
  return { origin, tab_id };
}

export function getTabDisplayAddress(addr: { id?: string; tab_id?: string; canonical_url?: string }): string {
  if (addr.canonical_url && addr.canonical_url.length > 0) {
    return addr.canonical_url;
  }
  return addr.tab_id ?? addr.id ?? "";
}

export type ApiV2CompatibilityResult =
  | { ok: true; negotiated: number }
  | { ok: false; negotiated: null; error: string };

export function checkApiVersionV2Compatibility(
  serverApi: Partial<HealthApiVersionV2> | null | undefined,
  clientMin: number = GRID_V2_API_MIN,
  clientMax: number = GRID_V2_API_MAX,
): ApiV2CompatibilityResult {
  if (!Number.isInteger(clientMin) || !Number.isInteger(clientMax) || clientMin <= 0 || clientMax < clientMin) {
    return { ok: false, negotiated: null, error: `Invalid client API version range ${clientMin}..${clientMax}` };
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
  if (typeof sMin !== "number" || typeof sMax !== "number" || !Number.isInteger(sMin) || !Number.isInteger(sMax) || sMin <= 0 || sMax < sMin) {
    return { ok: false, negotiated: null, error: `Invalid server API version range ${String(sMin)}..${String(sMax)}` };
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

export interface CreateHostPageTerminalSpawnSpec {
  cwd?: string;
  argv?: string[];
  env?: Record<string, string>;
  cols?: number;
  rows?: number;
}

export interface CreateHostPageTerminalSpec {
  spawn?: CreateHostPageTerminalSpawnSpec;
}

export interface CreateHostPageRequest {
  hostId: string;
  title?: string;
  select: boolean;
  tab: {
    kind: "terminal";
    title?: string;
    terminal?: CreateHostPageTerminalSpec;
  };
}

const CREATE_PAGE_ALLOWED_TOP_KEYS = new Set(["hostId", "title", "select", "tab"]);
const CREATE_PAGE_ALLOWED_TAB_KEYS = new Set(["kind", "title", "terminal"]);
const CREATE_PAGE_ALLOWED_TERMINAL_KEYS = new Set(["spawn"]);
const CREATE_PAGE_ALLOWED_SPAWN_KEYS = new Set(["cwd", "argv", "env", "cols", "rows"]);
const MAX_CREATE_PAGE_TITLE_LEN = 256;
const MAX_CREATE_PAGE_FIELD_LEN = 4096;
const MAX_CREATE_PAGE_ARGV = 64;
const MAX_CREATE_PAGE_ENV_ENTRIES = 64;

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isSafeBoundedString(value: unknown, maxLen: number): value is string {
  if (typeof value !== "string" || value.length > maxLen) return false;
  return !value.includes("\0");
}

/**
 * Strictly validate and normalize the narrowly-typed `hosts:create-page` IPC
 * payload. Accepts only a target `hostId` and a terminal Tab spec — never a
 * renderer-supplied URL, path, HTTP method, or headers.
 */
export function parseCreateHostPagePayload(
  payload: unknown,
  offlineHostId: string = "__offline__",
): CreateHostPageRequest | null {
  if (!isPlainRecord(payload)) return null;
  for (const key of Object.keys(payload)) {
    if (!CREATE_PAGE_ALLOWED_TOP_KEYS.has(key)) return null;
  }

  const rawHostId = payload.hostId;
  if (typeof rawHostId !== "string") return null;
  const hostId = rawHostId.trim();
  if (
    hostId.length === 0 ||
    hostId.length > 128 ||
    hostId === offlineHostId ||
    hasUnsafePathOrControl(hostId) ||
    /\s/.test(hostId)
  ) {
    return null;
  }

  let title: string | undefined;
  if (payload.title !== undefined) {
    if (!isSafeBoundedString(payload.title, MAX_CREATE_PAGE_TITLE_LEN)) return null;
    title = payload.title;
  }

  let select = true;
  if (payload.select !== undefined) {
    if (typeof payload.select !== "boolean") return null;
    select = payload.select;
  }

  const rawTab = payload.tab;
  if (!isPlainRecord(rawTab)) return null;
  for (const key of Object.keys(rawTab)) {
    if (!CREATE_PAGE_ALLOWED_TAB_KEYS.has(key)) return null;
  }
  if (rawTab.kind !== "terminal") return null;

  let tabTitle: string | undefined;
  if (rawTab.title !== undefined) {
    if (!isSafeBoundedString(rawTab.title, MAX_CREATE_PAGE_TITLE_LEN)) return null;
    tabTitle = rawTab.title;
  }

  let terminal: CreateHostPageTerminalSpec | undefined;
  if (rawTab.terminal !== undefined) {
    if (!isPlainRecord(rawTab.terminal)) return null;
    for (const key of Object.keys(rawTab.terminal)) {
      if (!CREATE_PAGE_ALLOWED_TERMINAL_KEYS.has(key)) return null;
    }
    const spec: CreateHostPageTerminalSpec = {};
    if (rawTab.terminal.spawn !== undefined) {
      if (!isPlainRecord(rawTab.terminal.spawn)) return null;
      for (const key of Object.keys(rawTab.terminal.spawn)) {
        if (!CREATE_PAGE_ALLOWED_SPAWN_KEYS.has(key)) return null;
      }
      const spawn: CreateHostPageTerminalSpawnSpec = {};
      if (rawTab.terminal.spawn.cwd !== undefined) {
        if (!isSafeBoundedString(rawTab.terminal.spawn.cwd, MAX_CREATE_PAGE_FIELD_LEN)) return null;
        spawn.cwd = rawTab.terminal.spawn.cwd;
      }
      if (rawTab.terminal.spawn.argv !== undefined) {
        if (
          !Array.isArray(rawTab.terminal.spawn.argv) ||
          rawTab.terminal.spawn.argv.length > MAX_CREATE_PAGE_ARGV
        ) {
          return null;
        }
        const argv: string[] = [];
        for (const arg of rawTab.terminal.spawn.argv) {
          if (!isSafeBoundedString(arg, MAX_CREATE_PAGE_FIELD_LEN)) return null;
          argv.push(arg);
        }
        spawn.argv = argv;
      }
      if (rawTab.terminal.spawn.env !== undefined) {
        if (!isPlainRecord(rawTab.terminal.spawn.env)) return null;
        const entries = Object.entries(rawTab.terminal.spawn.env);
        if (entries.length > MAX_CREATE_PAGE_ENV_ENTRIES) return null;
        const env: Record<string, string> = {};
        for (const [k, v] of entries) {
          if (
            !isSafeBoundedString(k, MAX_CREATE_PAGE_TITLE_LEN) ||
            k.length === 0 ||
            !isSafeBoundedString(v, MAX_CREATE_PAGE_FIELD_LEN)
          ) {
            return null;
          }
          env[k] = v;
        }
        spawn.env = env;
      }
      if (rawTab.terminal.spawn.cols !== undefined) {
        const cols = rawTab.terminal.spawn.cols;
        if (typeof cols !== "number" || !Number.isInteger(cols) || cols < 1 || cols > 1000) return null;
        spawn.cols = cols;
      }
      if (rawTab.terminal.spawn.rows !== undefined) {
        const rows = rawTab.terminal.spawn.rows;
        if (typeof rows !== "number" || !Number.isInteger(rows) || rows < 1 || rows > 1000) return null;
        spawn.rows = rows;
      }
      spec.spawn = spawn;
    }
    terminal = spec;
  }

  return {
    hostId,
    ...(title !== undefined ? { title } : {}),
    select,
    tab: {
      kind: "terminal",
      ...(tabTitle !== undefined ? { title: tabTitle } : {}),
      ...(terminal !== undefined ? { terminal } : {}),
    },
  };
}

export function parseGridV2ErrorBody(
  bodyText: string,
  fallbackStatus: number,
  fallbackMessage: string,
): { error: string; errorCode: string; currentRev?: number } {
  try {
    const parsed: unknown = JSON.parse(bodyText);
    if (isPlainRecord(parsed)) {
      const code =
        typeof parsed.code === "string" && parsed.code.trim() !== ""
          ? parsed.code.trim()
          : `HTTP_${fallbackStatus}`;
      const error =
        typeof parsed.error === "string" && parsed.error.trim() !== ""
          ? parsed.error.trim()
          : fallbackMessage;
      const currentRev =
        typeof parsed.current_rev === "number" && Number.isFinite(parsed.current_rev)
          ? parsed.current_rev
          : undefined;
      return {
        error,
        errorCode: code,
        ...(currentRev !== undefined ? { currentRev } : {}),
      };
    }
  } catch {
    // Non-JSON error body; fall back to HTTP status summary.
  }
  return {
    error: fallbackMessage,
    errorCode: `HTTP_${fallbackStatus}`,
  };
}

export type ParsedCreatePageResponse =
  | {
      ok: true;
      page: Record<string, unknown> & { id: string };
      tab: Record<string, unknown> & { id: string };
      workspace: Record<string, unknown> & { host_id: string; rev: number };
      selection?: unknown;
    }
  | { ok: false; error: string };

export function parseCreatePageResponse(bodyText: string): ParsedCreatePageResponse {
  let parsed: unknown;
  try {
    parsed = JSON.parse(bodyText);
  } catch {
    return { ok: false, error: "malformed JSON" };
  }
  if (!isPlainRecord(parsed)) return { ok: false, error: "expected object" };
  const { page, tab, workspace, selection } = parsed;
  if (!isPlainRecord(page) || typeof page.id !== "string" || !isValidPublicId("page", page.id)) {
    return { ok: false, error: "invalid page.id" };
  }
  if (!isPlainRecord(tab) || typeof tab.id !== "string" || !isValidPublicId("tab", tab.id)) {
    return { ok: false, error: "invalid tab.id" };
  }
  if (
    !isPlainRecord(workspace) ||
    typeof workspace.host_id !== "string" ||
    workspace.host_id.trim() === "" ||
    typeof workspace.rev !== "number" ||
    !Number.isFinite(workspace.rev)
  ) {
    return { ok: false, error: "invalid workspace" };
  }
  return {
    ok: true,
    page: page as Record<string, unknown> & { id: string },
    tab: tab as Record<string, unknown> & { id: string },
    workspace: workspace as Record<string, unknown> & { host_id: string; rev: number },
    ...(selection !== undefined ? { selection } : {}),
  };
}
