import { test, expect, type Page } from "@playwright/test";

/**
 * Tier-1 tooltip system (`Tip`) on pure Grid routes (`/` and `/workspace`):
 *   1. keyboard focus opens the styled tip immediately,
 *   2. hover opens the styled tip with label + dim modifier note and no native
 *      `title=` bubble,
 *   3. coarse pointers suppress the tooltip layer completely,
 *   4. GridStatusBar's ⌘K hint chip carries the registry-resolved chord `<kbd>`.
 *
 * Shared setup: tests navigate to `/`; the coarse-pointer test mocks
 * `(pointer: coarse)` via `addInitScript`; the status-bar test expands the
 * status bar via `seedStatusBarExpanded`.
 */

function mockCoarsePointer(page: Page) {
  return page.addInitScript(() => {
    const orig = window.matchMedia;
    window.matchMedia = function (q: string) {
      if (q === "(pointer: coarse)" || q === "(any-pointer: coarse)") {
        return {
          matches: true,
          media: q,
          addEventListener: () => {},
          removeEventListener: () => {},
          addListener: () => {},
          removeListener: () => {},
          onchange: null,
          dispatchEvent: () => true,
        } as MediaQueryList;
      }
      return orig.call(window, q);
    };
  });
}

test.describe("Tier-1 tooltips (Tip)", () => {
  /**
   * Proves: tooltips are visible to keyboard users — `Tip` opens on
   * `:focus-visible` with no delay and wires `role="tooltip"` +
   * `aria-describedby`.
   *
   * Steps:
   * 1. Navigate to `/` and wait for `Refresh page`.
   * 2. Press Tab until `Grid home` receives focus.
   * 3. Assert `role="tooltip"` is visible reading "Host" and `aria-describedby` is set.
   */
  test("keyboard focus opens the styled tip immediately", async ({ page }) => {
    await page.goto("/");
    const refresh = page.getByRole("button", { name: "Refresh page" });
    await expect(refresh).toBeVisible({ timeout: 10_000 });

    const brand = page.getByRole("link", { name: "Grid home" });
    let focused = false;
    for (let i = 0; i < 12 && !focused; i++) {
      await page.keyboard.press("Tab");
      focused = await brand.evaluate((el) => el === document.activeElement);
    }
    expect(focused, "brand link never received keyboard focus").toBe(true);

    const tooltip = page.getByRole("tooltip", { name: /Host/ });
    await expect(tooltip).toBeVisible();
    await expect(brand).toHaveAttribute("aria-describedby", /.+/);
  });

  /**
   * Proves: hover shows the styled tip with label + dim modifier note, with
   * no native `title=` attribute, and Escape dismisses.
   *
   * Steps:
   * 1. Navigate to `/` and wait for `Refresh page`.
   * 2. Assert `Refresh page` has no `title` attribute.
   * 3. Hover `Refresh page`; assert tooltip reads "Refresh page" and "⇧click: force".
   * 4. Press Escape; assert tooltip closes.
   */
  test("hover opens the styled tip (label + dim note), no native title bubble", async ({
    page,
  }) => {
    await page.goto("/");
    const refresh = page.getByRole("button", { name: "Refresh page" });
    await expect(refresh).toBeVisible({ timeout: 10_000 });

    await expect(refresh).not.toHaveAttribute("title", /.*/);

    await refresh.hover();
    const tooltip = page.getByRole("tooltip");
    await expect(tooltip).toBeVisible();
    await expect(tooltip).toContainText("Refresh page");
    await expect(tooltip).toContainText("⇧click: force");

    await page.keyboard.press("Escape");
    await expect(tooltip).toHaveCount(0);
  });

  /**
   * Proves: under `pointer: coarse`, `Tip` suppresses tooltips on hover/focus
   * and omits `aria-describedby`.
   *
   * Steps:
   * 1. Install coarse-pointer matchMedia mock and navigate to `/`.
   * 2. Hover and focus `Refresh page`.
   * 3. Wait past open delay and assert zero tooltips and no `aria-describedby`.
   */
  test("coarse pointers get no tooltip layer at all", async ({ page }) => {
    await mockCoarsePointer(page);
    await page.goto("/");
    const refresh = page.getByRole("button", { name: "Refresh page" });
    await expect(refresh).toBeVisible({ timeout: 10_000 });

    await refresh.hover();
    await refresh.focus();
    await page.waitForTimeout(600);
    await expect(page.getByRole("tooltip")).toHaveCount(0);
    await expect(refresh).not.toHaveAttribute("aria-describedby", /.*/);
  });
});
