import type { DropSide, Rect } from "./layout-tree";

/** The layout-edge band: the outer 18 px of the layout box, on all four
 *  sides, at any tile count. */
export const ROOT_EDGE_PX = 18;
/** A tile-edge band is 25 % of the tile's axis… */
export const EDGE_BAND_FRACTION = 0.25;
/** …clamped to [28, 110] px. */
export const EDGE_BAND_MIN_PX = 28;
export const EDGE_BAND_MAX_PX = 110;
/** The per-viewport size floor gating drops and splits. */
export const MIN_TILE_W = 150;
export const MIN_TILE_H = 100;

/** A point in layout-box coordinates. */
export interface DropPoint {
  x: number;
  y: number;
}

/** The tile-edge band width for an axis length. */
export function edgeBand(dim: number): number {
  return Math.min(EDGE_BAND_MAX_PX, Math.max(EDGE_BAND_MIN_PX, dim * EDGE_BAND_FRACTION));
}

/**
 * The layout-edge zone at a point: the side whose distance from the box edge
 * is < ROOT_EDGE_PX (a corner goes to the NEAREST side), else null.
 */
export function rootZoneAt(box: Rect, point: DropPoint): DropSide | null {
  const dists: [DropSide, number][] = [
    ["left", point.x - box.x],
    ["right", box.x + box.w - point.x],
    ["top", point.y - box.y],
    ["bottom", box.y + box.h - point.y],
  ];
  let best: DropSide | null = null;
  let bestDist = ROOT_EDGE_PX;
  for (const [side, dist] of dists) {
    if (dist < bestDist) {
      best = side;
      bestDist = dist;
    }
  }
  return best;
}

/**
 * The zone inside one tile's rect: each side's band is `edgeBand` of that
 * axis; a point in no band is `center`; a corner (two bands) goes to the side
 * the pointer is deepest into (smallest distance/band ratio).
 */
export function zoneAt(rect: Rect, point: DropPoint): "center" | DropSide {
  const bands: [DropSide, number, number][] = [
    ["left", point.x - rect.x, edgeBand(rect.w)],
    ["right", rect.x + rect.w - point.x, edgeBand(rect.w)],
    ["top", point.y - rect.y, edgeBand(rect.h)],
    ["bottom", rect.y + rect.h - point.y, edgeBand(rect.h)],
  ];
  let zone: "center" | DropSide = "center";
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
