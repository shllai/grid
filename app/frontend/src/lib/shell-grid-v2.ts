/**
 * Renderer-side desktop shell bridge adapter for Grid Pages API v2 (`SHL-205`).
 *
 * Mirrors `app/desktop/src/grid-v2-bridge.ts` structurally over
 * `window.gridShell.gridV2` (exposed by `preload.ts` once `SHL-206` activates
 * the desktop v2 bridge).
 *
 * Invariants:
 * - Never sends internal `pane_<ULID>` identifiers over IPC.
 * - Validated structurally at runtime (safe no-op in plain browsers).
 */

import {
  getTabDisplayAddress,
  isValidHostId,
  isValidPageId,
  isValidPaneId,
  isValidTabId,
  parseCanonicalTabUrl,
  type WorkspaceSelection,
} from "@/types/grid-v2";

export interface ShellGridV2StatePayload {
  hostId?: string;
  durableHostId?: string;
  canonicalOrigin?: string | null;
  selectedPageId: string | null;
  focusedTabId: string | null;
  visibleTabIds: string[];
  activeWorkTabCount?: number;
  waitingCount?: number;
}

export interface ShellGridV2TabAddressPayload {
  hostId?: string;
  tabId: string;
  canonicalUrl?: string;
  displayAddress: string;
}

interface RawShellGridV2Bridge {
  setState: (payload: ShellGridV2StatePayload) => Promise<unknown>;
  setTabAddress?: (payload: ShellGridV2TabAddressPayload) => Promise<unknown>;
}

function getRawBridge(): RawShellGridV2Bridge | null {
  if (typeof window === "undefined") return null;
  const gs = window.gridShell;
  if (typeof gs !== "object" || gs === null || !("gridV2" in gs)) return null;
  const group = (gs as { gridV2: unknown }).gridV2;
  if (typeof group !== "object" || group === null || !("setState" in group)) return null;
  if (typeof (group as { setState: unknown }).setState !== "function") return null;
  return group as RawShellGridV2Bridge;
}

export function canShellGridV2(): boolean {
  return getRawBridge() !== null;
}

/**
 * Report the active host's Page/Tab selection to the desktop shell.
 * Filters/rejects any malformed or internal `pane_` ID before invoking IPC.
 */
export async function reportShellGridV2State(params: {
  hostId?: string;
  durableHostId?: string;
  canonicalOrigin?: string | null;
  selection: WorkspaceSelection;
  activeWorkTabCount?: number;
  waitingCount?: number;
}): Promise<boolean> {
  const bridge = getRawBridge();
  if (!bridge) return false;

  const { selection } = params;
  const selectedPageId =
    selection.selected_page_id && isValidPageId(selection.selected_page_id)
      ? selection.selected_page_id
      : null;
  const visibleTabIds = selection.visible_tab_ids.filter(
    (id) => !isValidPaneId(id) && isValidTabId(id),
  );
  const focusedTabId =
    selection.focused_tab_id &&
    !isValidPaneId(selection.focused_tab_id) &&
    isValidTabId(selection.focused_tab_id) &&
    (visibleTabIds.length === 0 || visibleTabIds.includes(selection.focused_tab_id))
      ? selection.focused_tab_id
      : null;

  const payload: ShellGridV2StatePayload = {
    ...(params.hostId ? { hostId: params.hostId } : {}),
    ...(params.durableHostId && isValidHostId(params.durableHostId)
      ? { durableHostId: params.durableHostId }
      : {}),
    ...(params.canonicalOrigin !== undefined ? { canonicalOrigin: params.canonicalOrigin } : {}),
    selectedPageId,
    focusedTabId,
    visibleTabIds,
    ...(params.activeWorkTabCount !== undefined
      ? { activeWorkTabCount: Math.max(0, Math.floor(params.activeWorkTabCount)) }
      : {}),
    ...(params.waitingCount !== undefined
      ? { waitingCount: Math.max(0, Math.floor(params.waitingCount)) }
      : {}),
  };

  try {
    const res = await bridge.setState(payload);
    return typeof res === "object" && res !== null && "ok" in res && res.ok === true;
  } catch {
    return false;
  }
}

/**
 * Report a server-formatted Tab address (with bare `tab_<12>` fallback) to the
 * desktop shell.
 */
export async function reportShellGridV2TabAddress(params: {
  hostId?: string;
  tabId: string;
  canonicalUrl?: string;
}): Promise<boolean> {
  const bridge = getRawBridge();
  if (!bridge || typeof bridge.setTabAddress !== "function") return false;
  if (isValidPaneId(params.tabId) || !isValidTabId(params.tabId)) return false;

  const parsed = params.canonicalUrl ? parseCanonicalTabUrl(params.canonicalUrl) : null;
  const canonicalUrl = parsed && parsed.tab_id === params.tabId ? params.canonicalUrl : undefined;
  const displayAddress = getTabDisplayAddress({
    id: params.tabId,
    canonical_url: canonicalUrl,
  });

  try {
    const res = await bridge.setTabAddress({
      ...(params.hostId ? { hostId: params.hostId } : {}),
      tabId: params.tabId,
      ...(canonicalUrl ? { canonicalUrl } : {}),
      displayAddress,
    });
    return typeof res === "object" && res !== null && "ok" in res && res.ok === true;
  } catch {
    return false;
  }
}
