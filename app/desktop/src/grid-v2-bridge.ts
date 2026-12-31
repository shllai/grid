/**
 * Pure (electron-free) desktop bridge state, validators, and host-isolation
 * guards for Grid Pages API v2 (`SHL-205`).
 *
 * Built against `app/desktop/src/grid-v2-contract.ts` and
 * `configs/fixtures/grid-v2/` independently of the Go server.
 *
 * Isolation boundary:
 * - No v1 dual-API fallback or legacy `ws_`/`stk_`/`sfc_`/`res_` aliases.
 * - Strictly forbids internal `pane_<ULID>` IDs across IPC boundaries.
 * - Wired into `main.ts` / `preload.ts` / `api-version.ts` at final cutover
 *   (`SHL-206`) via `DESKTOP_GRID_V2_ACTIVATION_POINT`.
 */

import {
  GRID_V2_API_MAX,
  GRID_V2_API_MIN,
  GRID_V2_API_VERSION,
  GRID_V2_API_VERSION_HEADER,
  GRID_V2_ERROR_STATUS,
  checkApiVersionV2Compatibility,
  getTabDisplayAddress,
  isValidPaneId,
  isValidPublicId,
  parseCanonicalTabUrl,
  type GridV2ErrorCode,
  type HealthApiVersionV2,
} from "./grid-v2-contract";

export const DESKTOP_GRID_V2_OFFLINE_HOST_ID = "__offline__";

/**
 * Explicit cutover seam for `SHL-206` (final activation PR).
 */
export const DESKTOP_GRID_V2_ACTIVATION_POINT = {
  issue: "SHL-205",
  activateIn: "SHL-206",
  bridgeModule: "app/desktop/src/grid-v2-bridge.ts",
  channels: {
    reportState: "grid-v2:state:set",
    getState: "grid-v2:state:get",
    reportTabAddress: "grid-v2:tab-address:set",
    validateMove: "grid-v2:tab:validate-move",
    webGuest: "grid-v2:web-guest",
  },
  swapTargets: [
    "app/desktop/src/api-version.ts (switch GRID_CLIENT_API_* to 2 via negotiateDesktopHostV2)",
    "app/desktop/src/preload.ts (expose window.gridShell.gridV2 IPC group)",
    "app/desktop/src/main.ts (register grid-v2:* IPC handlers using DesktopHostV2Registry)",
  ],
} as const;

export interface DesktopHealthV2Payload {
  status?: string;
  host_id?: string;
  hostname?: string;
  canonical_url?: string;
  api?: Partial<HealthApiVersionV2> | null;
  host?: {
    id?: string;
    canonical_url?: string;
  };
}

export type DesktopHostV2NegotiationResult =
  | {
      ok: true;
      negotiatedApiVersion: number;
      durableHostId: string;
      canonicalOrigin: string | null;
    }
  | {
      ok: false;
      status: number;
      code: GridV2ErrorCode;
      error: string;
    };

/**
 * Validate a host's `/api/health` response against API v2 (`X-Grid-Api-Version: 2`),
 * durable `host_<12>` identity, and optional registered HTTPS FQDN origin.
 */
export function negotiateDesktopHostV2(
  health: DesktopHealthV2Payload | null | undefined,
): DesktopHostV2NegotiationResult {
  const compat = checkApiVersionV2Compatibility(
    health?.api,
    GRID_V2_API_MIN,
    GRID_V2_API_MAX,
  );
  if (!compat.ok) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.incompatible_api_version,
      code: "incompatible_api_version",
      error: compat.error,
    };
  }

  const durableHostId = health?.host_id ?? health?.host?.id ?? "";
  if (!isValidPublicId("host", durableHostId)) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: `invalid or missing durable host_id "${durableHostId}" (expected host_<12>)`,
    };
  }

  const rawOrigin = (health?.canonical_url ?? health?.host?.canonical_url ?? "").trim();
  let canonicalOrigin: string | null = null;
  if (rawOrigin !== "") {
    // Verify via the strict canonical Tab URL parser using a valid sentinel tab ID.
    const probe = parseCanonicalTabUrl(`${rawOrigin.replace(/\/$/, "")}/tab_000000000000`);
    if (probe && probe.origin === rawOrigin) {
      canonicalOrigin = probe.origin;
    }
  }

  return {
    ok: true,
    negotiatedApiVersion: compat.negotiated,
    durableHostId,
    canonicalOrigin,
  };
}

export function buildDesktopV2Headers(): Readonly<Record<string, string>> {
  return {
    [GRID_V2_API_VERSION_HEADER]: String(GRID_V2_API_VERSION),
  };
}

// --- Host-Scoped Page & Tab Selection Registry ---

export interface DesktopHostV2SelectionReport {
  durableHostId?: string;
  canonicalOrigin?: string | null;
  selectedPageId?: string | null;
  focusedTabId?: string | null;
  visibleTabIds: string[];
  activeWorkTabCount?: number;
  waitingCount?: number;
}

export interface DesktopHostV2Entry {
  windowId: number;
  hostId: string;
  durableHostId: string | null;
  canonicalOrigin: string | null;
  selectedPageId: string | null;
  focusedTabId: string | null;
  visibleTabIds: string[];
  activeWorkTabCount: number;
  waitingCount: number;
}

export interface DesktopHostV2Registry {
  entries: DesktopHostV2Entry[];
  activeByWindow: Record<number, string>;
}

export function emptyDesktopHostV2Registry(): DesktopHostV2Registry {
  return { entries: [], activeByWindow: {} };
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

export type BridgeParseResult<T> =
  | { ok: true; value: T }
  | { ok: false; status: number; code: GridV2ErrorCode; error: string };

function rejectPaneId(field: string, value: string): BridgeParseResult<never> {
  return {
    ok: false,
    status: GRID_V2_ERROR_STATUS.invalid_request,
    code: "invalid_request",
    error: `${field} must not carry internal pane identifier "${value}"`,
  };
}

/**
 * Strictly validate an IPC host-state report from a renderer view.
 * Rejects any `pane_<ULID>`, legacy `ws_`/`stk_`/`sfc_`/`res_` prefixes,
 * malformed public IDs, or cross-host sender mismatches.
 */
export function parseV2HostStateReport(
  senderHostId: string | null | undefined,
  payload: unknown,
): BridgeParseResult<{ hostId: string; report: DesktopHostV2SelectionReport }> {
  if (!senderHostId || senderHostId === DESKTOP_GRID_V2_OFFLINE_HOST_ID) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: "offline or unbound view cannot publish host state",
    };
  }
  if (!isRecord(payload)) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: "state report must be an object",
    };
  }
  if ("hostId" in payload && payload.hostId !== undefined) {
    if (typeof payload.hostId !== "string" || payload.hostId !== senderHostId) {
      return {
        ok: false,
        status: GRID_V2_ERROR_STATUS.foreign_tab,
        code: "foreign_tab",
        error: `payload hostId does not match bound sender host "${senderHostId}"`,
      };
    }
  }
  if ("focusedPaneId" in payload || "paneId" in payload || "pane_id" in payload) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: "pane identifiers are strictly internal and forbidden in desktop IPC",
    };
  }

  let durableHostId: string | undefined;
  if ("durableHostId" in payload && payload.durableHostId !== undefined && payload.durableHostId !== null) {
    if (typeof payload.durableHostId !== "string" || !isValidPublicId("host", payload.durableHostId)) {
      return {
        ok: false,
        status: GRID_V2_ERROR_STATUS.invalid_request,
        code: "invalid_request",
        error: "invalid durableHostId (expected host_<12>)",
      };
    }
    durableHostId = payload.durableHostId;
  }

  let canonicalOrigin: string | null | undefined;
  if ("canonicalOrigin" in payload && payload.canonicalOrigin !== undefined) {
    if (payload.canonicalOrigin === null || payload.canonicalOrigin === "") {
      canonicalOrigin = null;
    } else if (typeof payload.canonicalOrigin === "string") {
      const probe = parseCanonicalTabUrl(`${payload.canonicalOrigin}/tab_000000000000`);
      if (!probe || probe.origin !== payload.canonicalOrigin) {
        return {
          ok: false,
          status: GRID_V2_ERROR_STATUS.invalid_request,
          code: "invalid_request",
          error: `invalid canonicalOrigin "${payload.canonicalOrigin}" (expected https://<fqdn>[:port])`,
        };
      }
      canonicalOrigin = probe.origin;
    } else {
      return {
        ok: false,
        status: GRID_V2_ERROR_STATUS.invalid_request,
        code: "invalid_request",
        error: "canonicalOrigin must be a string or null",
      };
    }
  }

  let selectedPageId: string | null | undefined;
  if ("selectedPageId" in payload && payload.selectedPageId !== undefined) {
    if (payload.selectedPageId === null) {
      selectedPageId = null;
    } else if (typeof payload.selectedPageId === "string") {
      if (isValidPaneId(payload.selectedPageId)) {
        return rejectPaneId("selectedPageId", payload.selectedPageId);
      }
      if (!isValidPublicId("page", payload.selectedPageId)) {
        return {
          ok: false,
          status: GRID_V2_ERROR_STATUS.invalid_request,
          code: "invalid_request",
          error: `invalid selectedPageId "${payload.selectedPageId}" (expected pg_<12>)`,
        };
      }
      selectedPageId = payload.selectedPageId;
    } else {
      return {
        ok: false,
        status: GRID_V2_ERROR_STATUS.invalid_request,
        code: "invalid_request",
        error: "selectedPageId must be a string or null",
      };
    }
  }

  let focusedTabId: string | null | undefined;
  if ("focusedTabId" in payload && payload.focusedTabId !== undefined) {
    if (payload.focusedTabId === null) {
      focusedTabId = null;
    } else if (typeof payload.focusedTabId === "string") {
      if (isValidPaneId(payload.focusedTabId)) {
        return rejectPaneId("focusedTabId", payload.focusedTabId);
      }
      if (!isValidPublicId("tab", payload.focusedTabId)) {
        return {
          ok: false,
          status: GRID_V2_ERROR_STATUS.invalid_request,
          code: "invalid_request",
          error: `invalid focusedTabId "${payload.focusedTabId}" (expected tab_<12>)`,
        };
      }
      focusedTabId = payload.focusedTabId;
    } else {
      return {
        ok: false,
        status: GRID_V2_ERROR_STATUS.invalid_request,
        code: "invalid_request",
        error: "focusedTabId must be a string or null",
      };
    }
  }

  const rawVisible = payload.visibleTabIds;
  if (!Array.isArray(rawVisible)) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: "visibleTabIds must be an array of tab_<12> IDs",
    };
  }
  const visibleTabIds: string[] = [];
  for (const item of rawVisible) {
    if (typeof item !== "string") {
      return {
        ok: false,
        status: GRID_V2_ERROR_STATUS.invalid_request,
        code: "invalid_request",
        error: "visibleTabIds entries must be strings",
      };
    }
    if (isValidPaneId(item)) return rejectPaneId("visibleTabIds", item);
    if (!isValidPublicId("tab", item)) {
      return {
        ok: false,
        status: GRID_V2_ERROR_STATUS.invalid_request,
        code: "invalid_request",
        error: `invalid visibleTabId "${item}" (expected tab_<12>)`,
      };
    }
    if (!visibleTabIds.includes(item)) visibleTabIds.push(item);
  }

  if (focusedTabId && visibleTabIds.length > 0 && !visibleTabIds.includes(focusedTabId)) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: `focusedTabId "${focusedTabId}" must be among visibleTabIds`,
    };
  }

  const activeWorkTabCount =
    typeof payload.activeWorkTabCount === "number" &&
    Number.isInteger(payload.activeWorkTabCount) &&
    payload.activeWorkTabCount >= 0
      ? payload.activeWorkTabCount
      : undefined;

  const waitingCount =
    typeof payload.waitingCount === "number" &&
    Number.isInteger(payload.waitingCount) &&
    payload.waitingCount >= 0
      ? payload.waitingCount
      : undefined;

  return {
    ok: true,
    value: {
      hostId: senderHostId,
      report: {
        ...(durableHostId !== undefined ? { durableHostId } : {}),
        ...(canonicalOrigin !== undefined ? { canonicalOrigin } : {}),
        ...(selectedPageId !== undefined ? { selectedPageId } : {}),
        ...(focusedTabId !== undefined ? { focusedTabId } : {}),
        visibleTabIds,
        ...(activeWorkTabCount !== undefined ? { activeWorkTabCount } : {}),
        ...(waitingCount !== undefined ? { waitingCount } : {}),
      },
    },
  };
}

export function upsertDesktopHostV2State(
  registry: DesktopHostV2Registry,
  windowId: number,
  hostId: string,
  report: DesktopHostV2SelectionReport,
): DesktopHostV2Registry {
  const existingIdx = registry.entries.findIndex(
    (e) => e.windowId === windowId && e.hostId === hostId,
  );
  const prev = existingIdx >= 0 ? registry.entries[existingIdx] : null;
  const nextEntry: DesktopHostV2Entry = {
    windowId,
    hostId,
    durableHostId: report.durableHostId ?? prev?.durableHostId ?? null,
    canonicalOrigin:
      report.canonicalOrigin !== undefined
        ? report.canonicalOrigin
        : (prev?.canonicalOrigin ?? null),
    selectedPageId:
      report.selectedPageId !== undefined ? report.selectedPageId : (prev?.selectedPageId ?? null),
    focusedTabId:
      report.focusedTabId !== undefined ? report.focusedTabId : (prev?.focusedTabId ?? null),
    visibleTabIds: [...report.visibleTabIds],
    activeWorkTabCount: report.activeWorkTabCount ?? prev?.activeWorkTabCount ?? 0,
    waitingCount: report.waitingCount ?? prev?.waitingCount ?? 0,
  };

  const entries =
    existingIdx >= 0
      ? registry.entries.map((e, idx) => (idx === existingIdx ? nextEntry : e))
      : [...registry.entries, nextEntry];

  return {
    entries,
    activeByWindow:
      registry.activeByWindow[windowId] !== undefined
        ? registry.activeByWindow
        : { ...registry.activeByWindow, [windowId]: hostId },
  };
}

/**
 * Switch a desktop window's active host while preserving the outgoing host's
 * Page/Tab selection and restoring the incoming host's cached selection.
 */
export function switchDesktopWindowHostV2(
  registry: DesktopHostV2Registry,
  windowId: number,
  nextHostId: string,
): {
  registry: DesktopHostV2Registry;
  previousHostId: string | null;
  incomingState: DesktopHostV2Entry | null;
} {
  const previousHostId = registry.activeByWindow[windowId] ?? null;
  const nextRegistry: DesktopHostV2Registry = {
    entries: registry.entries,
    activeByWindow: { ...registry.activeByWindow, [windowId]: nextHostId },
  };
  const incomingState =
    registry.entries.find((e) => e.windowId === windowId && e.hostId === nextHostId) ?? null;
  return { registry: nextRegistry, previousHostId, incomingState };
}

export function getDesktopHostV2State(
  registry: DesktopHostV2Registry,
  windowId: number,
  hostId: string,
): DesktopHostV2Entry | null {
  return registry.entries.find((e) => e.windowId === windowId && e.hostId === hostId) ?? null;
}

export function removeDesktopWindowV2(
  registry: DesktopHostV2Registry,
  windowId: number,
): DesktopHostV2Registry {
  const activeByWindow = { ...registry.activeByWindow };
  delete activeByWindow[windowId];
  return {
    entries: registry.entries.filter((e) => e.windowId !== windowId),
    activeByWindow,
  };
}

export function removeDesktopHostV2Everywhere(
  registry: DesktopHostV2Registry,
  hostId: string,
): DesktopHostV2Registry {
  const activeByWindow: Record<number, string> = {};
  for (const [winId, activeHost] of Object.entries(registry.activeByWindow)) {
    if (activeHost !== hostId) activeByWindow[Number(winId)] = activeHost;
  }
  return {
    entries: registry.entries.filter((e) => e.hostId !== hostId),
    activeByWindow,
  };
}

export function aggregateDesktopWaitingV2(registry: DesktopHostV2Registry): number {
  const counted = new Set<string>();
  let total = 0;
  for (const [winIdStr, hostId] of Object.entries(registry.activeByWindow)) {
    if (counted.has(hostId)) continue;
    const entry = getDesktopHostV2State(registry, Number(winIdStr), hostId);
    if (!entry) continue;
    counted.add(hostId);
    total += entry.waitingCount;
  }
  return total;
}

// --- Server-Formatted Tab Address Bridge Validation ---

export interface ValidatedDesktopTabAddress {
  tabId: string;
  canonicalUrl?: string;
  displayAddress: string;
  canCopyLink: boolean;
}

export function parseV2TabAddressPayload(
  payload: unknown,
  expectedCanonicalOrigin?: string | null,
): BridgeParseResult<ValidatedDesktopTabAddress> {
  if (!isRecord(payload)) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: "tab address payload must be an object",
    };
  }
  const tabId = payload.tabId;
  if (typeof tabId !== "string") {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: "tabId is required",
    };
  }
  if (isValidPaneId(tabId)) return rejectPaneId("tabId", tabId);
  if (!isValidPublicId("tab", tabId)) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: `invalid tabId "${tabId}" (expected tab_<12>)`,
    };
  }

  const rawUrl = payload.canonicalUrl;
  if (rawUrl === undefined || rawUrl === null || rawUrl === "") {
    return {
      ok: true,
      value: {
        tabId,
        displayAddress: getTabDisplayAddress({ tab_id: tabId }),
        canCopyLink: false,
      },
    };
  }

  if (typeof rawUrl !== "string") {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: "canonicalUrl must be a string",
    };
  }
  const parsed = parseCanonicalTabUrl(rawUrl);
  if (!parsed || parsed.tab_id !== tabId) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: `invalid canonicalUrl "${rawUrl}" for tab "${tabId}"`,
    };
  }
  if (expectedCanonicalOrigin && parsed.origin !== expectedCanonicalOrigin) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.foreign_tab,
      code: "foreign_tab",
      error: `canonicalUrl origin "${parsed.origin}" does not match bound host origin "${expectedCanonicalOrigin}"`,
    };
  }

  return {
    ok: true,
    value: {
      tabId,
      canonicalUrl: rawUrl,
      displayAddress: getTabDisplayAddress({ tab_id: tabId, canonical_url: rawUrl }),
      canCopyLink: true,
    },
  };
}

// --- Host-Scoped WebView Guest Keys & Cross-Host Move Guard ---

export function buildV2WebGuestKey(hostId: string, tabId: string): string | null {
  if (!hostId || hostId === DESKTOP_GRID_V2_OFFLINE_HOST_ID || !isValidPublicId("tab", tabId)) {
    return null;
  }
  return `v2:${hostId}:${tabId}`;
}

export function buildV2WebGuestIdentity(hostId: string, tabId: string): string | null {
  if (!hostId || hostId === DESKTOP_GRID_V2_OFFLINE_HOST_ID || !isValidPublicId("tab", tabId)) {
    return null;
  }
  return `grid-v2:${hostId}:${tabId}`;
}

export function parseV2WebGuestPayload(
  senderHostId: string | null | undefined,
  payload: unknown,
): BridgeParseResult<{ hostId: string; tabId: string; guestKey: string; identity: string }> {
  if (!senderHostId || senderHostId === DESKTOP_GRID_V2_OFFLINE_HOST_ID) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: "offline or unbound view cannot manage web guests",
    };
  }
  if (!isRecord(payload)) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: "web guest payload must be an object",
    };
  }
  if ("hostId" in payload && payload.hostId !== undefined && payload.hostId !== senderHostId) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.foreign_tab,
      code: "foreign_tab",
      error: `web guest hostId "${String(payload.hostId)}" does not match sender host "${senderHostId}"`,
    };
  }
  const tabId = payload.tabId;
  if (typeof tabId !== "string") {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: "tabId is required",
    };
  }
  if (isValidPaneId(tabId)) return rejectPaneId("tabId", tabId);
  if (!isValidPublicId("tab", tabId)) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: `invalid tabId "${tabId}" (expected tab_<12>)`,
    };
  }
  const guestKey = buildV2WebGuestKey(senderHostId, tabId)!;
  const identity = buildV2WebGuestIdentity(senderHostId, tabId)!;
  return { ok: true, value: { hostId: senderHostId, tabId, guestKey, identity } };
}

export function validateV2MoveBridgeRequest(
  senderDurableHostId: string,
  payload: unknown,
): BridgeParseResult<{ tabId: string; hostId: string }> {
  if (!isValidPublicId("host", senderDurableHostId)) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: `invalid sender host_id "${senderDurableHostId}"`,
    };
  }
  if (!isRecord(payload)) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: "move payload must be an object",
    };
  }
  const tabId = payload.tabId;
  if (typeof tabId !== "string") {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: "tabId is required",
    };
  }
  if (isValidPaneId(tabId)) return rejectPaneId("tabId", tabId);
  if (!isValidPublicId("tab", tabId)) {
    return {
      ok: false,
      status: GRID_V2_ERROR_STATUS.invalid_request,
      code: "invalid_request",
      error: `invalid tabId "${tabId}" (expected tab_<12>)`,
    };
  }
  if ("targetHostId" in payload && payload.targetHostId !== undefined) {
    if (typeof payload.targetHostId !== "string" || !isValidPublicId("host", payload.targetHostId)) {
      return {
        ok: false,
        status: GRID_V2_ERROR_STATUS.invalid_request,
        code: "invalid_request",
        error: `invalid targetHostId "${String(payload.targetHostId)}"`,
      };
    }
    if (payload.targetHostId !== senderDurableHostId) {
      return {
        ok: false,
        status: GRID_V2_ERROR_STATUS.cross_host_move_forbidden,
        code: "cross_host_move_forbidden",
        error: `cannot move tab ${tabId} from ${senderDurableHostId} to ${payload.targetHostId}`,
      };
    }
  }
  return { ok: true, value: { tabId, hostId: senderDurableHostId } };
}
