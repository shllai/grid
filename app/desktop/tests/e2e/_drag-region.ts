/**
 * Window drag region probe for the desktop e2e lane.
 *
 * Playwright input goes over CDP straight to the renderer, so it can click
 * through a region that swallows real mouse clicks. Specs therefore assert on
 * the region itself. `sweepTitleRows` rebuilds it from computed styles with
 * Chromium's own rules (`LocalFrameView::CollectDraggableRegions`, then
 * Electron's union/subtract over the list): walk elements in document order,
 * skip invisible and inline boxes, ignore z-index, and let the last box that
 * covers a point decide whether it drags.
 */
import type { Page } from "@playwright/test";

export type ProbePoint = {
  x: number;
  y: number;
  /** Row 1 is the titlebar strip, Row 2 the top bar header. */
  row: 1 | 2;
  /** Whether the point moves the window. */
  drags: boolean;
  /** What the pointer lands on there. */
  hit: "control" | "island" | "overlay" | "empty";
  /** Inside the right-hand tool slot. */
  inToolSlot: boolean;
  /** Short element description for failure messages. */
  target: string;
};

export type TitleRows = {
  points: ProbePoint[];
  /** Lowest edge any drag box reaches, and the header's bottom edge. */
  dragBottom: number;
  headerBottom: number;
};

/** Samples both title rows every 4px across and at three heights per row,
 *  leaving out points within 2px of an element edge. */
export function sweepTitleRows(page: Page): Promise<TitleRows> {
  return page.evaluate(() => {
    const CONTROL = "a, button, input, select, textarea, summary, [role='button'], [role^='menuitem'], [role='option']";
    const OVERLAY =
      "[role='dialog'], [role='menu'], [role='alertdialog'], [data-floating-ui-portal], .fixed.inset-0";
    const strip = document.querySelector('[data-testid="shell-titlebar-strip"]');
    const singleBar = strip?.getAttribute("data-single-bar") === "true";
    const header = document.querySelector("header");
    const slot = document.querySelector(".rk-terminal-tools");
    if (!strip || (!singleBar && (!header || !slot))) throw new Error("title rows are not mounted");

    const boxes: { drag: boolean; rect: DOMRect }[] = [];
    for (const el of document.querySelectorAll("*")) {
      const style = getComputedStyle(el);
      const region = style.getPropertyValue("-webkit-app-region") || style.getPropertyValue("app-region");
      if (region !== "drag" && region !== "no-drag") continue;
      if (style.visibility !== "visible" || style.display === "inline" || style.display === "contents") continue;
      const rect = el.getBoundingClientRect();
      if (rect.width > 0 && rect.height > 0) boxes.push({ drag: region === "drag", rect });
    }
    const inside = (r: DOMRect, x: number, y: number) => x >= r.left && x < r.right && y >= r.top && y < r.bottom;
    const dragsAt = (x: number, y: number) => {
      let drags = false;
      for (const box of boxes) if (inside(box.rect, x, y)) drags = box.drag;
      return drags;
    };

    const hitAt = (x: number, y: number): ProbePoint["hit"] => {
      const el = document.elementFromPoint(x, y);
      if (el?.closest(OVERLAY)) return "overlay";
      if (el?.closest(CONTROL)) return "control";
      return el?.closest(".rk-shell-no-drag") ? "island" : "empty";
    };

    const slotRect = slot ? slot.getBoundingClientRect() : null;
    const rows = singleBar ? [strip] : [strip, header!];
    const points: ProbePoint[] = [];
    for (const [index, rowEl] of rows.entries()) {
      const rect = rowEl.getBoundingClientRect();
      for (const fraction of [0.2, 0.5, 0.8]) {
        const y = Math.round(rect.top + rect.height * fraction);
        for (let x = Math.ceil(rect.left); x < rect.right; x += 4) {
          const hit = hitAt(x, y);
          // Skip a 2px margin at element edges: hit testing follows rounded
          // corners and device pixels, region boxes do neither.
          const edge = [[-2, -2], [2, -2], [-2, 2], [2, 2]].some(([dx, dy]) => hitAt(x + dx, y + dy) !== hit);
          if (edge) continue;
          const el = document.elementFromPoint(x, y);
          points.push({
            x,
            y,
            row: index === 0 ? 1 : 2,
            drags: dragsAt(x, y),
            hit,
            inToolSlot: slotRect !== null && inside(slotRect, x, y),
            target: el ? `${el.tagName.toLowerCase()}.${el.getAttribute("class") ?? ""}`.slice(0, 80) : "none",
          });
        }
      }
    }
    const bottomRow = singleBar ? strip : header!;
    return {
      points,
      dragBottom: Math.max(0, ...boxes.filter((b) => b.drag).map((b) => b.rect.bottom)),
      headerBottom: bottomRow.getBoundingClientRect().bottom,
    };
  });
}
