/**
 * Shared Tab drag-and-drop payload contract (`application/x-grid-tab+json`)
 * used across the multi-host Page sidebar, Pane Tab Bar pills, solo Tab Toolbar
 * grips, and Page stage drop targets.
 *
 * Invariants:
 * - Payload carries strictly `{ host_id, tab_id }` where `host_id` matches
 *   `host_<12>` and `tab_id` matches `tab_<12>`. Internal `pane_<ULID>` IDs
 *   are unconditionally rejected.
 * - `page_id` is intentionally omitted from the payload and resolved from live
 *   workspace state on drop so layout changes mid-drag never cause stale moves.
 * - `drop` always parses `dataTransfer.getData(GRID_TAB_DRAG_MIME)` first so
 *   external/synthetic payloads work without an in-window `dragstart`.
 * - An in-window `dragover` descriptor enables live hover refusal hints
 *   ("Tabs stay on <host>") despite Chromium hiding `getData()` during
 *   `dragover`.
 */

import {
  allTabIds,
  isValidHostId,
  isValidPaneId,
  isValidTabId,
  type TabMoveTarget,
  type TabV2,
  type WorkspaceDocV2,
} from "@/types/grid-v2";

export const GRID_TAB_DRAG_MIME = "application/x-grid-tab+json";
export const GRID_V2_TAB_DRAG_MIME = GRID_TAB_DRAG_MIME;

export interface GridTabDragPayload {
  host_id: string;
  tab_id: string;
}

export type GridV2TabDragPayload = GridTabDragPayload;

export interface GridTabDragDescriptor extends GridTabDragPayload {
  host_name?: string;
}

export type GridTabDragPreview =
  | { status: "payload"; payload: GridTabDragPayload }
  | { status: "opaque" }
  | { status: "invalid" };

export function formatNewPageDropHint(hostName: string): string {
  return `Move to a new Page on ${hostName}`;
}

export type GridTabDropTargetSpec =
  | { kind: "page"; targetHostId: string; targetPageId: string }
  | { kind: "tab"; targetHostId: string; targetPageId: string; targetTabId: string }
  | { kind: "new_page"; targetHostId: string };

export type GridTabDropResolution =
  | {
      kind: "move";
      payload: GridTabDragPayload;
      sourcePageId: string;
      target: TabMoveTarget;
      focus: true;
    }
  | {
      kind: "refuse_cross_host";
      payload: GridTabDragPayload;
      sourceHostName: string;
      message: string;
    }
  | {
      kind: "refuse_unavailable";
      payload: GridTabDragPayload;
      message: string;
    }
  | {
      kind: "noop_same_page";
      payload: GridTabDragPayload;
      sourcePageId: string;
      message: string;
    }
  | {
      kind: "invalid";
      message: string;
    };

export type GridV2TabDragMoveResolution =
  | {
      ok: true;
      hostId: string;
      tabId: string;
      sourcePageId: string;
      tab: TabV2;
    }
  | {
      ok: false;
      reason: "missing_workspace" | "cross_host" | "tab_not_found";
      message: string;
      hostId?: string;
      payloadHostId: string;
      tabId: string;
    };

let activeDragDescriptor: GridTabDragDescriptor | null = null;

function setActiveGridTabDrag(descriptor: GridTabDragDescriptor | null): void {
  if (!descriptor) {
    activeDragDescriptor = null;
    return;
  }
  const validated = validateGridTabDragPayload(descriptor);
  if (!validated) {
    activeDragDescriptor = null;
    return;
  }
  activeDragDescriptor = {
    ...validated,
    ...(descriptor.host_name ? { host_name: descriptor.host_name } : {}),
  };
}

export function getActiveGridTabDrag(): GridTabDragDescriptor | null {
  return activeDragDescriptor;
}

export function clearActiveGridTabDrag(): void {
  activeDragDescriptor = null;
}

/**
 * Validate an unknown value as a `GridTabDragPayload`. Rejects malformed
 * objects, missing fields, and internal `pane_<ULID>` identifiers.
 */
export function validateGridTabDragPayload(value: unknown): GridTabDragPayload | null {
  if (typeof value !== "object" || value === null) return null;
  const rec = value as Record<string, unknown>;
  const hostId = typeof rec.host_id === "string" ? rec.host_id.trim() : "";
  const tabId = typeof rec.tab_id === "string" ? rec.tab_id.trim() : "";
  if (!hostId || !tabId) return null;
  if (isValidPaneId(tabId) || isValidPaneId(hostId)) return null;
  if (!isValidHostId(hostId) || !isValidTabId(tabId)) return null;
  return { host_id: hostId, tab_id: tabId };
}

export function isValidGridV2TabDragPayload(value: unknown): value is GridV2TabDragPayload {
  return validateGridTabDragPayload(value) !== null;
}

export function parseGridTabDragPayload(raw: string): GridTabDragPayload | null {
  if (!raw || typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  try {
    const parsed: unknown = JSON.parse(trimmed);
    return validateGridTabDragPayload(parsed);
  } catch {
    return null;
  }
}

export const parseGridV2TabDragPayload = parseGridTabDragPayload;

export function serializeGridV2TabDragPayload(
  payload: GridV2TabDragPayload,
): string | null {
  const validated = validateGridTabDragPayload(payload);
  if (!validated) return null;
  return JSON.stringify(validated);
}

export function writeGridTabDragPayload(
  dataTransfer: Pick<DataTransfer, "setData" | "effectAllowed"> | null | undefined,
  payload: GridTabDragPayload,
  opts?: { hostName?: string },
): boolean {
  const validated = validateGridTabDragPayload(payload);
  if (!validated) return false;
  if (dataTransfer) {
    try {
      dataTransfer.effectAllowed = "move";
    } catch {
      // Synthetic DataTransfer mocks may define effectAllowed as read-only.
    }
    dataTransfer.setData(GRID_TAB_DRAG_MIME, JSON.stringify(validated));
    dataTransfer.setData("text/plain", validated.tab_id);
  }
  setActiveGridTabDrag({
    ...validated,
    ...(opts?.hostName ? { host_name: opts.hostName } : {}),
  });
  return true;
}

export function writeGridV2TabDragData(
  dataTransfer: Pick<DataTransfer, "setData" | "effectAllowed"> | null | undefined,
  payload: GridV2TabDragPayload,
  opts?: { hostName?: string },
): boolean {
  if (!dataTransfer) return false;
  return writeGridTabDragPayload(dataTransfer, payload, opts);
}

export function hasGridTabDragPayload(
  dataTransfer: Pick<DataTransfer, "types"> | null | undefined,
): boolean {
  if (activeDragDescriptor !== null) return true;
  if (!dataTransfer?.types) return false;
  const types = Array.from(dataTransfer.types);
  return types.includes(GRID_TAB_DRAG_MIME);
}

export function hasGridV2TabDragType(
  dataTransfer: Pick<DataTransfer, "types"> | null | undefined,
): boolean {
  if (!dataTransfer?.types) return false;
  return Array.from(dataTransfer.types).includes(GRID_V2_TAB_DRAG_MIME);
}

/**
 * Resolve drag preview metadata during `dragover`. Inspects `dataTransfer`
 * first (supporting synthetic events without `dragstart`), falls back to the
 * in-window descriptor when Chromium hides `getData()` during `dragover`, and
 * distinguishes unreadable cross-window drags (`opaque`) from malformed
 * payloads (`invalid`).
 */
export function readGridTabDragPreview(
  dataTransfer: Pick<DataTransfer, "getData"> | null | undefined,
): GridTabDragPreview {
  if (dataTransfer) {
    const raw = dataTransfer.getData(GRID_TAB_DRAG_MIME);
    if (raw && raw.length > 0) {
      const parsed = parseGridTabDragPayload(raw);
      return parsed ? { status: "payload", payload: parsed } : { status: "invalid" };
    }
  }
  if (activeDragDescriptor) {
    return {
      status: "payload",
      payload: {
        host_id: activeDragDescriptor.host_id,
        tab_id: activeDragDescriptor.tab_id,
      },
    };
  }
  return { status: "opaque" };
}

/**
 * Read `{ host_id, tab_id }` from `dataTransfer` on `drop`.
 * Always inspects `application/x-grid-tab+json` first so external/synthetic
 * header payloads work without a prior `dragstart` in the sidebar. Only
 * falls back to the in-window descriptor when `getData` returns empty string.
 */
export function readGridTabDragPayload(
  dataTransfer: Pick<DataTransfer, "getData"> | null | undefined,
): GridTabDragPayload | null {
  if (dataTransfer) {
    const raw = dataTransfer.getData(GRID_TAB_DRAG_MIME);
    if (raw && raw.length > 0) {
      return parseGridTabDragPayload(raw);
    }
  }
  return activeDragDescriptor
    ? { host_id: activeDragDescriptor.host_id, tab_id: activeDragDescriptor.tab_id }
    : null;
}

export function readGridV2TabDragData(
  dataTransfer: Pick<DataTransfer, "getData"> | null | undefined,
): GridV2TabDragPayload | null {
  if (!dataTransfer) return null;
  const raw = dataTransfer.getData(GRID_V2_TAB_DRAG_MIME);
  if (raw && raw.length > 0) {
    return parseGridTabDragPayload(raw);
  }
  return activeDragDescriptor
    ? { host_id: activeDragDescriptor.host_id, tab_id: activeDragDescriptor.tab_id }
    : null;
}

/**
 * Resolve the current Page owning `tabId` from live workspace state.
 * Never trusts stale Page IDs from drag metadata.
 */
export function resolveCurrentPageForTab(
  workspace: WorkspaceDocV2 | null | undefined,
  tabId: string,
): string | null {
  if (!workspace || !isValidTabId(tabId)) return null;
  const tab = workspace.tabs[tabId];
  if (tab && workspace.pages[tab.page_id]) {
    if (allTabIds(workspace.pages[tab.page_id].layout).includes(tabId)) {
      return tab.page_id;
    }
  }
  for (const pageId of workspace.page_order) {
    const page = workspace.pages[pageId];
    if (page && allTabIds(page.layout).includes(tabId)) {
      return pageId;
    }
  }
  return null;
}

/**
 * Validate a stage drop payload against the active host workspace and resolve
 * its live source Page.
 */
export function resolveGridV2TabDragMove(
  workspace: WorkspaceDocV2 | null | undefined,
  payload: GridV2TabDragPayload,
): GridV2TabDragMoveResolution {
  if (!workspace) {
    return {
      ok: false,
      reason: "missing_workspace",
      message: "Workspace is not loaded",
      payloadHostId: payload.host_id,
      tabId: payload.tab_id,
    };
  }
  if (payload.host_id !== workspace.host_id) {
    const hostLabel = workspace.name || workspace.host_id;
    return {
      ok: false,
      reason: "cross_host",
      message: `Tabs stay on ${hostLabel}`,
      hostId: workspace.host_id,
      payloadHostId: payload.host_id,
      tabId: payload.tab_id,
    };
  }
  const sourcePageId = resolveCurrentPageForTab(workspace, payload.tab_id);
  const tab = workspace.tabs[payload.tab_id];
  if (!tab || !sourcePageId) {
    return {
      ok: false,
      reason: "tab_not_found",
      message: `Tab ${payload.tab_id} is no longer on this host`,
      hostId: workspace.host_id,
      payloadHostId: payload.host_id,
      tabId: payload.tab_id,
    };
  }
  return {
    ok: true,
    hostId: workspace.host_id,
    tabId: tab.id,
    sourcePageId,
    tab,
  };
}

/**
 * Resolve a sidebar drag-and-drop operation against live multi-host state.
 */
export function resolveGridTabDrop(params: {
  payload: GridTabDragPayload | null;
  target: GridTabDropTargetSpec;
  targetHostAvailable: boolean;
  sourceWorkspace?: WorkspaceDocV2 | null;
  targetWorkspace?: WorkspaceDocV2 | null;
  hostNamesById?: Record<string, string>;
}): GridTabDropResolution {
  const { payload, target, targetHostAvailable, sourceWorkspace, targetWorkspace, hostNamesById } =
    params;

  const validated = validateGridTabDragPayload(payload);
  if (!validated) {
    return { kind: "invalid", message: "Invalid Tab drag payload" };
  }

  const sourceHostName =
    hostNamesById?.[validated.host_id] ||
    sourceWorkspace?.name ||
    (activeDragDescriptor?.host_id === validated.host_id ? activeDragDescriptor.host_name : undefined) ||
    validated.host_id;

  if (validated.host_id !== target.targetHostId) {
    return {
      kind: "refuse_cross_host",
      payload: validated,
      sourceHostName,
      message: `Tabs stay on ${sourceHostName}`,
    };
  }

  if (!targetHostAvailable || !targetWorkspace || targetWorkspace.host_id !== target.targetHostId) {
    return {
      kind: "refuse_unavailable",
      payload: validated,
      message: `${sourceHostName} is unavailable`,
    };
  }

  const sourcePageId = resolveCurrentPageForTab(targetWorkspace, validated.tab_id);
  if (!sourcePageId) {
    return {
      kind: "invalid",
      message: `Tab ${validated.tab_id} no longer exists on ${sourceHostName}`,
    };
  }

  const sourceTab = targetWorkspace.tabs[validated.tab_id];
  if (!sourceTab) {
    return {
      kind: "invalid",
      message: `Tab ${validated.tab_id} is missing from workspace`,
    };
  }

  if (target.kind === "new_page") {
    return {
      kind: "move",
      payload: validated,
      sourcePageId,
      target: {
        mode: "new_page",
        page_title: sourceTab.title,
      },
      focus: true,
    };
  }

  if (target.targetPageId === sourcePageId) {
    return {
      kind: "noop_same_page",
      payload: validated,
      sourcePageId,
      message: `Drop on another Page in ${sourceHostName} or on ${sourceHostName} for a new Page`,
    };
  }

  if (target.kind === "tab") {
    const destTab = targetWorkspace.tabs[target.targetTabId];
    if (destTab && destTab.page_id === target.targetPageId && destTab.id !== validated.tab_id) {
      return {
        kind: "move",
        payload: validated,
        sourcePageId,
        target: {
          mode: "tab_pane",
          target_tab_id: destTab.id,
        },
        focus: true,
      };
    }
  }

  return {
    kind: "move",
    payload: validated,
    sourcePageId,
    target: {
      mode: "page_top_left",
      target_page_id: target.targetPageId,
    },
    focus: true,
  };
}
