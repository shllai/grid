/**
 * Pure helpers for the surface-layout model (spec docs/specs/surface-layout.md).
 *
 * The terminal route's center is a LAYOUT MANAGER: one or more tiles (offers
 * gated by a per-viewport size floor, never a tile count), each
 * rendering a surface (a (substrate, lens) pair), arranged as a canonical
 * split TREE (`lib/layout-tree.ts`) with per-viewer divider SIZES. The tree
 * is shared tab state: it rides the `@rk_win_layout` window option in the
 * window payload (tree form; the legacy preset strings parse permanently),
 * and `effectiveLayout` is its only read (parse + degrade, never a rewrite).
 * Sizes and the zoomed surface are per-viewer localStorage state, never in
 * the URL. This module owns availability degradation, the tree verbs behind
 * the tile verbs, the sizes/zoom storage wrappers, and the one-release
 * inbound-only translation input for the retired `?view=` / `?panel=`
 * params (and their localStorage predecessors).
 *
 * Everything here mirrors the shipped `window-view.ts` / `right-panel.ts`
 * pattern: pure and DOM-free except thin try/catch-noop localStorage
 * wrappers, so the render branch in `app.tsx` AND the unit tests share one
 * drift-free source. Availability reuses `window-view.ts`'s capability
 * helpers (`hasCode`) as the single source — `tty` and `web` are
 * the always-available surfaces (the muxed relay supports N clients per pane,
 * so duplicate tty tiles of one window are legal; web's empty-URL content is
 * the onboarding state, so the lens always exists).
 */

import {
  bareLeaves,
  insertBeside,
  isForeignLeaf,
  isLeaf,
  leafAddress,
  leafIds,
  leaves,
  layoutRects,
  parseLayoutTree,
  parseLeafAddress,
  pathOf,
  removeLeaf,
  slotLeaves,
  slotOrder,
  swapLeaves,
  templateOf,
  templatesFor,
  NOMINAL_BOX,
  SPLIT_GAP_PX,
  TEMPLATES,
  type DropSide,
  type LayoutLeaf,
  type LayoutNode,
  type LayoutSizes,
  type Rect,
  type SurfaceKind,
  type TemplateName,
} from "./layout-tree";
import { MIN_TILE_H, MIN_TILE_W } from "./grid-layout";
import { hasCode, hasGui, type GuiHost, type ViewWindow } from "./window-view";

export type { LayoutNode, LayoutSizes, Rect, SurfaceKind, TemplateName };
export {
  bareLeaves,
  isForeignLeaf,
  isLeaf,
  leafIds,
  leafNodes,
  leaves,
  layoutRects,
  parseLayoutTree,
  pathOf,
  serializeLayoutTree,
  slotLeaves,
  slotOrder,
  structureSig,
  templateOf,
  templatesFor,
  TEMPLATE_LABEL,
  TEMPLATES,
  NOMINAL_BOX,
  SPLIT_GAP_PX,
} from "./layout-tree";

export type Layout = LayoutNode;

export const SURFACE_LABEL: Record<SurfaceKind, string> = {
  tty: "Terminal",
  web: "Web",
  code: "Code",
  gui: "GUI",
};

const SURFACE_KINDS: SurfaceKind[] = ["tty", "web", "code", "gui"];

function isSurfaceKind(value: string): value is SurfaceKind {
  return (SURFACE_KINDS as string[]).includes(value);
}

function zoomLeafKind(id: string): SurfaceKind | undefined {
  const foreign = parseLeafAddress(id);
  if (foreign !== null) return foreign.kind;
  const hash = id.indexOf("#");
  const raw = hash < 0 ? id : id.slice(0, hash);
  return isSurfaceKind(raw) ? raw : undefined;
}

/**
 * The surfaces a window can tile (the shared registry the rail, layout, and
 * switcher all key off). The order is the positional surface digits' order —
 * ⌘1 tty, ⌘2 code, ⌘3 web, ⌘4 gui (`lib/keybindings.ts`) — so the toggle
 * group, switch group, and palette lists always render in shortcut order.
 * Availability reuses the window-view helpers as the single source of truth;
 * reachability is NOT part of availability (it governs a surface's content,
 * not its presence). `web` is unconditional — the lens always exists;
 * `hasWebUrl` selects its content (onboarding vs live iframe), so the
 * degradation ladder never drops a web tile. `gui` is a per-HOST capability:
 * it lands last, iff the threaded host signal's `enabled` is true.
 */
export function availableTiles(
  win: ViewWindow | null | undefined,
  host?: GuiHost,
): SurfaceKind[] {
  const tiles: SurfaceKind[] = ["tty"];
  if (hasCode(win)) tiles.push("code");
  tiles.push("web");
  if (hasGui(host)) tiles.push("gui");
  return tiles;
}

/**
 * Degrade a parsed layout against the window's current capabilities: drop
 * each unavailable leaf via removeLeaf + normalise, keeping the remaining
 * structure. Returns `null` when NOTHING is left (a fully-invalid value — the
 * caller falls through to the ladder's next rung). `tty` and `web` never
 * degrade; `gui` degrades with the threaded host signal's `enabled` — off ⇒
 * the gui tile drops out of the rendered layout while `@rk_win_layout` keeps
 * its value, with no write on either transition. A FOREIGN leaf (`@N/<kind>`)
 * is never degraded by the ROUTE window's capabilities — it tiles its home
 * window's surface, whose record carries the capability; dead homes are
 * `pruneDeadLeaves`' job, not this ladder's.
 */
export function degradeLayout(
  tree: Layout,
  win: ViewWindow | null | undefined,
  host?: GuiHost,
): Layout | null {
  const available = availableTiles(win, host);
  let out: LayoutNode | null = tree;
  for (;;) {
    const ids = leafIds(out);
    const idx = ids.findIndex((id) => {
      if (parseLeafAddress(id) !== null) return false;
      const kind = zoomLeafKind(id);
      return kind === undefined || !available.includes(kind);
    });
    if (idx < 0) return out;
    out = removeLeaf(out, ids[idx]);
    if (out === null) return null;
  }
}

/**
 * The layout a window renders: the shared `@rk_win_layout` value from the
 * payload, parsed and degraded against the window's available tiles. An
 * unset, malformed, or fully-unavailable value falls back to the bare `tty`
 * leaf (`tty` is in every `availableTiles` result). Purely a READ — the
 * option value is never rewritten here.
 */
export function effectiveLayout(
  win: ViewWindow | null | undefined,
  host?: GuiHost,
): Layout {
  const parsed = parseLayoutTree(win?.layout);
  if (parsed) {
    const degraded = degradeLayout(parsed, win, host);
    if (degraded) return degraded;
  }
  return { leaf: "tty" };
}

// ── mutations (verbs) ───────────────────────────────────────────────────────

/**
 * The per-viewport size floor as an offer gate: true when every leaf of
 * `tree` lays out at ≥ MIN_TILE_W × MIN_TILE_H in `box` (`sizes` the
 * pre-order fraction override, as in `layoutRects`). Gates OFFERS only —
 * addSurface, `Layout: <Template>` rows, the surface toggle — a stored tree
 * under the floor still renders as-is.
 */
export function fitsFloor(
  tree: Layout,
  sizes: LayoutSizes | undefined,
  box: Rect,
): boolean {
  for (const rect of layoutRects(tree, box, sizes).values()) {
    if (rect.w < MIN_TILE_W || rect.h < MIN_TILE_H) return false;
  }
  return true;
}

/** The bounding box of a measured rect set — the box the floor is checked
 *  against when the caller passes live leaf rects. */
export function boundingBox(rects: Map<string, Rect>): Rect | null {
  let x0 = Infinity;
  let y0 = Infinity;
  let x1 = -Infinity;
  let y1 = -Infinity;
  for (const r of rects.values()) {
    x0 = Math.min(x0, r.x);
    y0 = Math.min(y0, r.y);
    x1 = Math.max(x1, r.x + r.w);
    y1 = Math.max(y1, r.y + r.h);
  }
  return x1 >= x0 && y1 >= y0 ? { x: x0, y: y0, w: x1 - x0, h: y1 - y0 } : null;
}

/**
 * Rail toggle open: split the FOCUSED tile along its longer axis (ties →
 * horizontal), the new leaf landing after it (right or bottom); when that
 * result breaks the size floor in the caller's box, try the remaining tiles
 * largest-first, and refuse (`null`) only when no split fits the floor.
 * `focusedId` absent ⇒ the last leaf in reading order. Uses the caller's
 * measured rects when given (desktop — the floor is checked against their
 * bounding box) and the nominal box otherwise (mobile, the CLI). The added
 * leaf is a kind or a full `LayoutLeaf` (a foreign `{leaf, home}` tiles
 * another window's surface). Also refused: a repeated bare non-tty kind, and
 * a foreign address already in the tree.
 *
 * `sizes` (the viewer's stored divider fractions for the CURRENT structure)
 * switches the floor check off the default fractions: a candidate is checked
 * against rects estimated from the current ones — the split tile halves on
 * the split axis, every other tile keeps its rect.
 */
export function addSurface(
  tree: Layout,
  added: SurfaceKind | LayoutLeaf,
  rects?: Map<string, Rect>,
  focusedId?: string,
  sizes?: LayoutSizes,
): Layout | null {
  const newLeaf: LayoutLeaf = typeof added === "string" ? { leaf: added } : added;
  const ids = leafIds(tree);
  if (isForeignLeaf(newLeaf)) {
    if (ids.includes(leafAddress(newLeaf))) return null;
  } else if (newLeaf.leaf !== "tty" && bareLeaves(tree).includes(newLeaf.leaf)) {
    return null;
  }
  const resolved = rects ?? layoutRects(tree, NOMINAL_BOX, sizes);
  const box = (rects !== undefined ? boundingBox(rects) : null) ?? NOMINAL_BOX;
  const area = (id: string): number => {
    const r = resolved.get(id);
    return r === undefined ? 0 : r.w * r.h;
  };
  const focused =
    focusedId !== undefined && ids.includes(focusedId) ? focusedId : ids[ids.length - 1];
  const candidates = [
    focused,
    ...[...ids].sort((a, b) => area(b) - area(a)).filter((id) => id !== focused),
  ];
  const fits = (r: Rect): boolean => r.w >= MIN_TILE_W && r.h >= MIN_TILE_H;
  for (const id of candidates) {
    const path = pathOf(tree, id);
    const rect = resolved.get(id);
    if (path === null || rect === undefined) continue;
    const side: DropSide = rect.w >= rect.h ? "right" : "bottom";
    const next = insertBeside(tree, path, side, newLeaf);
    if (sizes === undefined) {
      if (fitsFloor(next, undefined, box)) return next;
      continue;
    }
    const halfLen = ((side === "right" ? rect.w : rect.h) - SPLIT_GAP_PX) / 2;
    const kept: Rect = side === "right" ? { ...rect, w: halfLen } : { ...rect, h: halfLen };
    const grown: Rect =
      side === "right"
        ? { x: rect.x + rect.w - halfLen, y: rect.y, w: halfLen, h: rect.h }
        : { x: rect.x, y: rect.y + rect.h - halfLen, w: rect.w, h: halfLen };
    if ([...resolved.values()].every(fits) && fits(kept) && fits(grown)) return next;
  }
  return null;
}

/**
 * ✕ Close: the leaf drops out via removeLeaf + normalise; its neighbours
 * absorb its share and the remaining STRUCTURE is kept (closing one tile of a
 * column leaves a column). Returns `null` when the close is disallowed — the
 * last tile never closes (✕ hidden there) — or the leaf is absent.
 */
export function closeSurface(tree: Layout, leafId: string): Layout | null {
  return removeLeaf(tree, leafId);
}

/**
 * ◧ Promote: swap the leaf with slot A — the template's main tile
 * (`slotOrder(tree)[0]`), or the first leaf in reading order for a custom
 * tree. A no-op when the leaf is absent or already slot A.
 */
export function promote(tree: Layout, leafId: string): Layout {
  const ids = leafIds(tree);
  if (!ids.includes(leafId)) return tree;
  const main = slotOrder(tree)[0];
  const mainId = ids[leaves(tree).indexOf(main)];
  if (mainId === leafId) return tree;
  return swapLeaves(tree, leafId, mainId);
}

/**
 * Template jump (the ▦ chip's popover): rebuild `TEMPLATES[name](n)` from the
 * current slot order — lossy for a custom tree, preserving foreign `@N/<kind>`
 * leaf identities. Returns `null` when the name is not a template for the
 * current tile count.
 */
export function applyTemplate(tree: Layout, name: TemplateName): Layout | null {
  const n = leaves(tree).length;
  if (!templatesFor(n).includes(name)) return null;
  return TEMPLATES[name](slotLeaves(tree));
}

/**
 * ▦ Cycle template: the next entry of `templatesFor(n)` after the current
 * template (wrapping), preserving foreign `@N/<kind>` leaf identities. A
 * custom tree cycles to the first template; one tile is a no-op.
 */
export function cycleTemplate(tree: Layout): Layout {
  const n = leaves(tree).length;
  const ring = templatesFor(n);
  if (ring.length === 0) return tree;
  const slots = slotLeaves(tree);
  const current = templateOf(tree).name;
  const idx = ring.findIndex((t) => t === current);
  const next = ring[(idx + 1) % ring.length];
  return TEMPLATES[next](slots);
}
