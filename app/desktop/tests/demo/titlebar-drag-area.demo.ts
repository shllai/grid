/**
 * Demo: the area that moves the window, recorded for PR evidence. Nothing in
 * the UI shows a drag region, so the spec paints every sampled point that
 * moves the window green across both title rows. The `--before` pass paints the
 * base ref's SPA with the same probe.
 *
 * Runs only under `just demo titlebar-drag-area` (app/desktop's
 * playwright.demo.config.ts), against the throwaway e2e rig; `_demo.ts`
 * supplies the seeded config home, the launched shell, the host page and the
 * display recording. The paint comes from `_drag-region.ts`, which applies
 * Chromium's region rules to the live page. It is not a recording of a native
 * window drag.
 */
import type { Page } from "@playwright/test";
import { test, expect, beat, READY_TIMEOUT } from "./_demo";
import { hostOrigins } from "../e2e/_shell";
import { sweepTitleRows } from "../e2e/_drag-region";

/** Replaces the painted points with the current region. */
async function paintDragArea(page: Page): Promise<void> {
  const { points } = await sweepTitleRows(page);
  await page.evaluate((drags) => {
    document.getElementById("demo-drag-area")?.remove();
    const layer = document.createElement("div");
    layer.id = "demo-drag-area";
    layer.style.cssText = "position:fixed;inset:0;pointer-events:none;z-index:9999";
    for (const { x, y } of drags) {
      const dot = document.createElement("div");
      dot.style.cssText = `position:absolute;left:${x - 2}px;top:${y - 4}px;width:4px;height:8px;background:rgba(34,197,94,.6)`;
      layer.append(dot);
    }
    document.body.append(layer);
  }, points.filter((p) => p.drags).map(({ x, y }) => ({ x, y })));
}

test.describe("titlebar drag area demo", () => {
  /**
   * Proves: empty space across both title rows moves the window, and it stops
   * doing so under an open menu or the command palette.
   *
   * Steps:
   * 1. Open `/workspace`; paint the drag area at rest; `beat()`.
   * 2. Open the overflow menu, repaint, `beat()`, close it.
   * 3. Open the command palette, repaint, `beat()`, close it.
   * 4. Repaint at rest; `beat()`.
   */
  test("the painted area is what moves the window", async ({ hostPage }) => {
    await hostPage.goto(new URL("/workspace", hostOrigins().a).href);
    await expect(hostPage.getByTestId("shell-host-square")).toHaveCount(2, { timeout: READY_TIMEOUT });
    await paintDragArea(hostPage);
    await beat(hostPage, 2_500);

    await hostPage.locator(".rk-terminal-tools").getByRole("button", { name: /more controls/i }).click();
    await expect(hostPage.getByRole("menu").first()).toBeVisible();
    await paintDragArea(hostPage);
    await beat(hostPage, 2_000);
    await hostPage.keyboard.press("Escape");
    await expect(hostPage.getByRole("menu")).toHaveCount(0);

    await hostPage.evaluate(() => document.dispatchEvent(new CustomEvent("palette:open")));
    await expect(hostPage.getByRole("dialog")).toBeVisible();
    await paintDragArea(hostPage);
    await beat(hostPage, 2_000);
    await hostPage.keyboard.press("Escape");
    await expect(hostPage.getByRole("dialog")).toHaveCount(0);

    await paintDragArea(hostPage);
    await beat(hostPage, 1_500);
  });
});
