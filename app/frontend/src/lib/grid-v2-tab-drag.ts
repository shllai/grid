/**
 * Shared Tab drag-and-drop payload contract (`application/x-grid-tab+json`)
 * used across the multi-host Page sidebar (`SHL-200`) and Pane headers/pills
 * (`SHL-199`).
 *
 * Invariants:
 * - Payload carries strictly `{ host_id, tab_id }` where `host_id` matches
 *   `host_<12>` and `tab_id` matches `tab_<12>`. Internal `pane_<ULID>` IDs
 *   are unconditionally rejected.
 * - `drop` always parses `dataTransfer.getData(GRID_TAB_DRAG_MIME)` first so
 *   external/synthetic payloads (such as Pane header grips or pills) work
 *   without a sidebar `dragstart`.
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
  type WorkspaceDocV2,
} from "@/types/grid-v2";

export const GRID_TAB_DRAG_MIME = "application/x-grid-tab+json";

export interface GridTabDragPayload {
  host_id: string;
  tab_id: string;
}

export interface GridTabDragDescriptor extends GridTabDragPayload {
  host_name?: string;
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

let activeDragDescriptor: GridTabDragDescriptor | null = null;

export function setActiveGridTabDrag(descriptor: GridTabDragDescriptor | null): void {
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

export function parseGridTabDragPayload(raw: string): GridTabDragPayload | null {
  if (!raw || typeof raw !== "string") return null;
  try {
    const parsed: unknown = JSON.parse(raw);
    return validateGridTabDragPayload(parsed);
  } catch {
    return null;
  }
}

export function writeGridTabDragPayload(
  dataTransfer: DataTransfer | null | undefined,
  payload: GridTabDragPayload,
  opts?: { hostName?: string },
): boolean {
  const validated = validateGridTabDragPayload(payload);
  if (!validated) return false;
  if (dataTransfer) {
    dataTransfer.effectAllowed = "move";
    dataTransfer.setData(GRID_TAB_DRAG_MIME, JSON.stringify(validated));
    dataTransfer.setData("text/plain", validated.tab_id);
  }
  setActiveGridTabDrag({
    ...validated,
    ...(opts?.hostName ? { host_name: opts.hostName } : {}),
  });
  return true;
}

export function hasGridTabDragPayload(
  dataTransfer: DataTransfer | null | undefined,
): boolean {
  if (activeDragDescriptor !== null) return true;
  if (!dataTransfer) return false;
  const types = Array.from(dataTransfer.types ?? []);
  return types.includes(GRID_TAB_DRAG_MIME);
}

/**
 * Read `{ host_id, tab_id }` from `dataTransfer` on `drop`.
 * Always inspects `application/x-grid-tab+json` first so external/synthetic
 * header payloads work without a prior `dragstart` in the sidebar. Only
 * falls back to the in-window descriptor when `getData` returns empty string.
 */
export function readGridTabDragPayload(
  dataTransfer: DataTransfer | null | undefined,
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
 * Resolve a drag-and-drop operation against live host state.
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

  if (!targetHostAvailable || !targetWorkspace) {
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
      message: `Drop on another Page in ${sourceHostName} or on + for a new Page`,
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
