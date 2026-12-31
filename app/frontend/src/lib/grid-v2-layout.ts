/**
 * Clean-break layout geometry, split weight clamping, Tab-addressed drop
 * targets, focus traversal, and live split stream posture for Grid Pages v2
 * (`Host/Workspace -> Page -> internal Pane -> Tab`).
 *
 * Invariant: internal `pane_<ULID>` identifiers never appear in public
 * navigation, drop-target, or action outputs; every operation addresses Tabs
 * (`tab_<12>`) or split tree child-index `path`s.
 */

import type { StreamPriority } from "@/lib/gmux/types";
import {
  allTabIds,
  findPaneByTab,
  topLeftPane,
  visibleTabIds,
  type LayoutNodeV2,
  type LayoutPaneNode,
  type PageV2,
  type SplitDir,
  type SplitSide,
  type TabKind,
} from "@/types/grid-v2";

export const PAGE_ROOT_EDGE_PX = 18;
export const PAGE_EDGE_BAND_FRACTION = 0.25;
export const PAGE_EDGE_BAND_MIN_PX = 28;
export const PAGE_EDGE_BAND_MAX_PX = 110;
export const PAGE_MIN_TILE_W = 150;
export const PAGE_MIN_TILE_H = 100;
export const PAGE_SPLIT_GAP_PX = 6;

export interface PageRect {
  x: number;
  y: number;
  w: number;
  h: number;
}

export interface PagePoint {
  x: number;
  y: number;
}

export type PageDropSide = "left" | "right" | "top" | "bottom";

/**
 * Geometry of one leaf Pane slot in a Page layout.
 * Addressed strictly by `activeTabId`, `tabIds`, and tree `path` (no `pane_` ID).
 */
export interface PagePaneBox {
  path: number[];
  activeTabId: string;
  tabIds: string[];
  rect: PageRect;
}

export interface PageSashGeom {
  path: number[];
  dir: SplitDir;
  weights: number[];
  index: number;
  rect: PageRect;
  containerSize: number;
}

export interface PageGeometry {
  panes: PagePaneBox[];
  sashes: PageSashGeom[];
}

export interface PageDropTarget {
  mode: "tab_pane" | "split_tab";
  targetTabId: string;
  side?: PageDropSide;
  dir?: SplitDir;
  splitSide?: SplitSide;
  ratio?: number;
  previewRect: PageRect;
  label: string;
  valid: boolean;
  invalidReason?: string;
}

export interface TerminalStreamPosture {
  visible: boolean;
  focused: boolean;
  priority: StreamPriority;
  acceptsKeyboardInput: boolean;
  activeCursor: boolean;
}

export interface TabKindMeta {
  kind: TabKind;
  label: string;
  glyph: string;
}

export function tabKindMeta(kind: TabKind): TabKindMeta {
  switch (kind) {
    case "terminal":
      return { kind, label: "Terminal", glyph: ">_" };
    case "webview":
      return { kind, label: "Web", glyph: "◎" };
    case "plan":
      return { kind, label: "Plan", glyph: "◈" };
    case "settings":
      return { kind, label: "Settings", glyph: "⚙" };
  }
}

export function pageEdgeBand(dim: number): number {
  return Math.min(
    PAGE_EDGE_BAND_MAX_PX,
    Math.max(PAGE_EDGE_BAND_MIN_PX, dim * PAGE_EDGE_BAND_FRACTION),
  );
}

export function pageZoneAt(rect: PageRect, point: PagePoint): "center" | PageDropSide {
  const bands: [PageDropSide, number, number][] = [
    ["left", point.x - rect.x, pageEdgeBand(rect.w)],
    ["right", rect.x + rect.w - point.x, pageEdgeBand(rect.w)],
    ["top", point.y - rect.y, pageEdgeBand(rect.h)],
    ["bottom", rect.y + rect.h - point.y, pageEdgeBand(rect.h)],
  ];
  let zone: "center" | PageDropSide = "center";
  let bestRatio = 1;
  for (const [side, dist, band] of bands) {
    const ratio = dist / band;
    if (dist < band && ratio < bestRatio) {
      zone = side;
      bestRatio = ratio;
    }
  }
  return zone;
}

export function normalizePageWeights(weights: number[], count: number): number[] {
  if (count <= 0) return [];
  if (weights.length !== count) {
    return new Array<number>(count).fill(1 / count);
  }
  let sum = 0;
  for (const w of weights) {
    if (!Number.isFinite(w) || w <= 0) {
      return new Array<number>(count).fill(1 / count);
    }
    sum += w;
  }
  return weights.map((w) => w / sum);
}

export function equalizePageWeights(count: number): number[] {
  if (count <= 1) return [1];
  const eq = 1 / count;
  const out = new Array<number>(count).fill(eq);
  let sum = 0;
  for (let i = 0; i < count - 1; i++) sum += out[i];
  out[count - 1] = 1 - sum;
  return out;
}

export function clampPageSplitWeightsDrag(
  weights: number[],
  sashIndex: number,
  deltaPx: number,
  containerSizePx: number,
  dir: SplitDir,
): number[] {
  const n = weights.length;
  if (n < 2 || sashIndex < 0 || sashIndex >= n - 1 || containerSizePx <= 0) {
    return weights;
  }
  const norm = normalizePageWeights(weights, n);
  const pairWeight = norm[sashIndex] + norm[sashIndex + 1];
  const minPx = dir === "h" ? PAGE_MIN_TILE_W : PAGE_MIN_TILE_H;
  const minWeight = Math.min(pairWeight * 0.48, minPx / containerSizePx);
  const deltaW = deltaPx / containerSizePx;

  let leftW = norm[sashIndex] + deltaW;
  let rightW = pairWeight - leftW;
  if (leftW < minWeight) {
    leftW = minWeight;
    rightW = pairWeight - leftW;
  } else if (rightW < minWeight) {
    rightW = minWeight;
    leftW = pairWeight - rightW;
  }

  const next = [...norm];
  next[sashIndex] = leftW;
  next[sashIndex + 1] = rightW;
  return normalizePageWeights(next, n);
}

export function computePageGeometry(
  layout: LayoutNodeV2 | null | undefined,
  rect: PageRect,
  splitGapPx: number = PAGE_SPLIT_GAP_PX,
): PageGeometry {
  const panes: PagePaneBox[] = [];
  const sashes: PageSashGeom[] = [];
  if (!layout) return { panes, sashes };

  function walk(cur: LayoutNodeV2, box: PageRect, path: number[]): void {
    if (cur.type === "pane") {
      panes.push({
        path,
        activeTabId: cur.active_tab_id,
        tabIds: [...cur.tab_ids],
        rect: box,
      });
      return;
    }
    const n = cur.children.length;
    if (n === 0) return;

    const totalGap = Math.max(0, n - 1) * splitGapPx;
    const isH = cur.dir === "h";
    const axisSize = Math.max(0, (isH ? box.w : box.h) - totalGap);
    const weights = normalizePageWeights(cur.weights, n);

    let cursor = isH ? box.x : box.y;
    for (let i = 0; i < n; i++) {
      const childSpan = axisSize * weights[i];
      const childBox: PageRect = isH
        ? { x: cursor, y: box.y, w: childSpan, h: box.h }
        : { x: box.x, y: cursor, w: box.w, h: childSpan };
      walk(cur.children[i], childBox, [...path, i]);

      cursor += childSpan;
      if (i < n - 1) {
        const sashRect: PageRect = isH
          ? { x: cursor, y: box.y, w: splitGapPx, h: box.h }
          : { x: box.x, y: cursor, w: box.w, h: splitGapPx };
        sashes.push({
          path,
          dir: cur.dir,
          weights,
          index: i,
          rect: sashRect,
          containerSize: axisSize,
        });
        cursor += splitGapPx;
      }
    }
  }

  walk(layout, rect, []);
  return { panes, sashes };
}

function sideToSplitSpec(side: PageDropSide): { dir: SplitDir; splitSide: SplitSide } {
  switch (side) {
    case "left":
      return { dir: "h", splitSide: "before" };
    case "right":
      return { dir: "h", splitSide: "after" };
    case "top":
      return { dir: "v", splitSide: "before" };
    case "bottom":
      return { dir: "v", splitSide: "after" };
  }
}

function halfRect(rect: PageRect, side: PageDropSide): PageRect {
  switch (side) {
    case "left":
      return { x: rect.x, y: rect.y, w: rect.w / 2, h: rect.h };
    case "right":
      return { x: rect.x + rect.w / 2, y: rect.y, w: rect.w / 2, h: rect.h };
    case "top":
      return { x: rect.x, y: rect.y, w: rect.w, h: rect.h / 2 };
    case "bottom":
      return { x: rect.x, y: rect.y + rect.h / 2, w: rect.w, h: rect.h / 2 };
  }
}

function meetsTileFloor(rect: PageRect, dir: SplitDir, gapPx: number): boolean {
  if (dir === "h") {
    return (rect.w - gapPx) / 2 >= PAGE_MIN_TILE_W && rect.h >= PAGE_MIN_TILE_H;
  }
  return rect.w >= PAGE_MIN_TILE_W && (rect.h - gapPx) / 2 >= PAGE_MIN_TILE_H;
}

/**
 * Resolve a pointer drop on a Page stage into a Tab-ID-addressed `MoveTabReqV2`
 * target (`tab_pane` or `split_tab`), never exposing internal `pane_` IDs.
 */
export function resolvePageDropTarget(
  stageRect: PageRect,
  paneBoxes: PagePaneBox[],
  point: PagePoint,
  sourceTabId: string,
  splitGapPx: number = PAGE_SPLIT_GAP_PX,
): PageDropTarget | null {
  if (
    point.x < stageRect.x ||
    point.x > stageRect.x + stageRect.w ||
    point.y < stageRect.y ||
    point.y > stageRect.y + stageRect.h
  ) {
    return null;
  }

  for (const box of paneBoxes) {
    const r = box.rect;
    if (point.x < r.x || point.x > r.x + r.w || point.y < r.y || point.y > r.y + r.h) {
      continue;
    }

    const samePane = box.tabIds.includes(sourceTabId);
    const isSoloSelf = samePane && box.tabIds.length <= 1;
    const anchorTabId =
      box.activeTabId !== sourceTabId
        ? box.activeTabId
        : (box.tabIds.find((id) => id !== sourceTabId) ?? box.activeTabId);

    const zone = pageZoneAt(r, point);
    if (zone === "center") {
      if (samePane) return null;
      return {
        mode: "tab_pane",
        targetTabId: anchorTabId,
        previewRect: r,
        label: "Stack into pane",
        valid: true,
      };
    }

    const { dir, splitSide } = sideToSplitSpec(zone);
    const previewRect = halfRect(r, zone);
    if (isSoloSelf) {
      return {
        mode: "split_tab",
        targetTabId: anchorTabId,
        side: zone,
        dir,
        splitSide,
        ratio: 0.5,
        previewRect,
        label: "Cannot split solo tab with itself",
        valid: false,
        invalidReason: "Cannot split a 1-tab pane with itself",
      };
    }
    const floorOk = meetsTileFloor(r, dir, splitGapPx);
    return {
      mode: "split_tab",
      targetTabId: anchorTabId,
      side: zone,
      dir,
      splitSide,
      ratio: 0.5,
      previewRect,
      label: floorOk
        ? `Split ${zone}`
        : `Pane too small (< ${PAGE_MIN_TILE_W}×${PAGE_MIN_TILE_H}px)`,
      valid: floorOk,
      invalidReason: floorOk
        ? undefined
        : `Minimum pane size is ${PAGE_MIN_TILE_W}×${PAGE_MIN_TILE_H}px`,
    };
  }

  return null;
}

export function applyOptimisticSplitWeightsV2(
  node: LayoutNodeV2 | null,
  path: number[],
  weights: number[],
): LayoutNodeV2 | null {
  if (!node) return null;
  if (path.length === 0) {
    if (node.type !== "split") return node;
    return { ...node, weights: normalizePageWeights(weights, node.children.length) };
  }
  if (node.type !== "split") return node;
  const [head, ...rest] = path;
  if (head < 0 || head >= node.children.length) return node;
  const nextChildren = [...node.children];
  const updated = applyOptimisticSplitWeightsV2(nextChildren[head], rest, weights);
  if (updated) nextChildren[head] = updated;
  return { ...node, children: nextChildren };
}

export function applyOptimisticSelectTabV2(
  node: LayoutNodeV2 | null,
  tabId: string,
): LayoutNodeV2 | null {
  if (!node) return null;
  if (node.type === "pane") {
    return node.tab_ids.includes(tabId) ? { ...node, active_tab_id: tabId } : node;
  }
  return {
    ...node,
    children: node.children
      .map((ch) => applyOptimisticSelectTabV2(ch, tabId))
      .filter((ch): ch is LayoutNodeV2 => ch !== null),
  };
}

export function focusedTabIdForPage(page: PageV2 | null | undefined): string | null {
  if (!page || !page.layout) return null;
  if (page.focused_tab_id && findPaneByTab(page.layout, page.focused_tab_id)) {
    return page.focused_tab_id;
  }
  return topLeftPane(page.layout)?.active_tab_id ?? null;
}

export function paneTabCountForTab(page: PageV2 | null | undefined, tabId: string): number {
  if (!page?.layout) return 0;
  const pane = findPaneByTab(page.layout, tabId);
  return pane ? pane.tab_ids.length : 0;
}

export function siblingTabIdsInPane(page: PageV2 | null | undefined, tabId: string): string[] {
  if (!page?.layout) return [];
  const pane = findPaneByTab(page.layout, tabId);
  return pane ? [...pane.tab_ids] : [];
}

/** Cycle through visible Tabs on a Page (Tab-ID addressed, never Pane IDs). */
export function getAdjacentVisibleTabId(
  layout: LayoutNodeV2 | null | undefined,
  currentTabId: string | null | undefined,
  delta: 1 | -1,
): string | null {
  const visible = visibleTabIds(layout ?? null);
  if (visible.length === 0) return null;
  if (!currentTabId) return visible[0];
  const idx = visible.indexOf(currentTabId);
  if (idx < 0) return visible[0];
  return visible[(idx + delta + visible.length) % visible.length];
}

/** Cycle through Tabs stacked inside the same Pane as `currentTabId`. */
export function getAdjacentTabInPane(
  layout: LayoutNodeV2 | null | undefined,
  currentTabId: string | null | undefined,
  delta: 1 | -1,
): string | null {
  if (!layout || !currentTabId) return null;
  const pane: LayoutPaneNode | null = findPaneByTab(layout, currentTabId);
  if (!pane || pane.tab_ids.length === 0) return null;
  const idx = pane.tab_ids.indexOf(currentTabId);
  if (idx < 0) return pane.tab_ids[0];
  return pane.tab_ids[(idx + delta + pane.tab_ids.length) % pane.tab_ids.length];
}

/**
 * Compute the live stream priority and keyboard/cursor focus posture for a
 * terminal Tab according to `docs/specs/surface-layout.md`:
 * - Every visible writable split subscribes at `high` priority so all resize
 *   and stream updates immediately.
 * - A visible read-only observer uses `normal`.
 * - A hidden Tab uses `paused`.
 * - Only the focused active Tab gets keyboard, IME, and active-cursor treatment.
 */
export function computeTerminalStreamPosture(params: {
  tabId: string;
  visibleTabIds: readonly string[];
  focusedTabId: string | null | undefined;
  readOnly?: boolean;
}): TerminalStreamPosture {
  const visible = params.visibleTabIds.includes(params.tabId);
  const focused = visible && params.focusedTabId === params.tabId;
  const readOnly = Boolean(params.readOnly);
  const priority: StreamPriority = !visible ? "paused" : readOnly ? "normal" : "high";
  return {
    visible,
    focused,
    priority,
    acceptsKeyboardInput: focused && !readOnly,
    activeCursor: focused,
  };
}

export function collectPageTabIds(page: PageV2 | null | undefined): string[] {
  return page?.layout ? allTabIds(page.layout) : [];
}
