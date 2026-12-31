import { test, expect, type Page } from "@playwright/test";
import { mockStateSocket } from "./_state-socket-mock";

/**
 * Verifies the top-bar `RefreshButton` on a Grid workspace route: it renders
 * in-bar before the always-present overflow chevron (`More controls`) with
 * retired chrome (theme/help/bell/dot) absent from the bar, and clicking it
 * performs a genuine `window.location.reload()`.
 *
 * Shared setup: `beforeEach` mocks `/api/grid/host`, `/api/grid/workspaces/*`,
 * `/api/servers`, `/ws/grid/terminals`, and `/ws/state`, then navigates to
 * `/workspace/default`.
 */

const HOST_ID = "host_y8m4k2qx7n3p";
const PAGE_ID = "pg_3mx8k4qp9w2d";
const TAB_ID = "tab_7kf3m9x2qp4d";

async function mockBackend(page: Page): Promise<void> {
  await page.routeWebSocket(/\/ws\/grid\/terminals/, () => {});
  await page.route("**/api/servers", (route) =>
    route.fulfill({ status: 200, contentType: "application/json", body: "[]" }),
  );
  await page.route("**/api/grid/workspace", (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        store_state: "ok",
        workspace: {
          schema_version: 3,
          host_id: HOST_ID,
          rev: 1,
          updated_at: "2026-12-29T00:00:00Z",
          name: "Default",
          selected_page_id: PAGE_ID,
          page_order: [PAGE_ID],
          pages: {
            [PAGE_ID]: {
              id: PAGE_ID,
              title: "Default",
              focused_pane_id: "pane_01",
              focused_tab_id: TAB_ID,
              layout: {
                type: "pane",
                id: "pane_01",
                active_tab_id: TAB_ID,
                tab_ids: [TAB_ID],
              },
              created_at: "2026-12-29T00:00:00Z",
              updated_at: "2026-12-29T00:00:00Z",
            },
          },
          tabs: {
            [TAB_ID]: {
              id: TAB_ID,
              page_id: PAGE_ID,
              kind: "webview",
              title: "Webview",
              webview: { url: "about:blank" },
              created_at: "2026-12-29T00:00:00Z",
              updated_at: "2026-12-29T00:00:00Z",
            },
          },
          plan_bindings: [],
        },
        selection: {
          selected_page_id: PAGE_ID,
          focused_tab_id: TAB_ID,
          visible_tab_ids: [TAB_ID],
        },
        tabs: {
          [TAB_ID]: { id: TAB_ID, kind: "webview", state: "ready" },
        },
        engine: { reachable: false, status: "stopped" },
      }),
    }),
  );
  await mockStateSocket(page, { sessions: "[]" });
}

const refreshButton = (page: Page) => page.getByRole("button", { name: "Refresh page" });

test.describe("Top-bar RefreshButton", () => {
  test.beforeEach(async ({ page }) => {
    await mockBackend(page);
    await page.goto(`/workspace/${HOST_ID}/${TAB_ID}`);
    await expect(page.getByTestId("grid-v2-shell")).toBeVisible({ timeout: 10_000 });
  });

  /**
   * Proves: on a Grid workspace route at 1280×800, `Refresh page` renders
   * in-bar before `More controls` (the trailing exempt block), with theme,
   * help, bell, and status dot absent from the top bar.
   *
   * Steps:
   * 1. Set viewport to 1280×800 and assert `Refresh page` is visible.
   * 2. Inspect `data-testid="top-bar-right"` in the DOM to verify ordering
   *    (Refresh → chevron last) and absence of retired chrome.
   */
  test("renders refresh before the right-most chevron, with theme/help/bell/dot gone from the bar", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await expect(refreshButton(page)).toBeVisible();

    const order = await page.evaluate(() => {
      const cluster = document.querySelector('[data-testid="top-bar-right"]');
      if (!cluster) return "no-cluster";
      if (cluster.querySelector('button[aria-label$=" theme"]')) return "theme-still-in-bar";
      if (cluster.querySelector('a[aria-label^="Help"]')) return "help-still-in-bar";
      if (cluster.querySelector('button[aria-label^="Notifications"]')) return "bell-still-in-bar";
      if (cluster.querySelector('[role="status"]')) return "dot-still-in-bar";
      const refresh = document.querySelector('button[aria-label="Refresh page"]');
      const chevron = document.querySelector('button[aria-label="More controls"]');
      if (!refresh || !chevron) return "missing";
      const FOLLOWING = Node.DOCUMENT_POSITION_FOLLOWING;
      const follows = (a: Element, b: Element) =>
        Boolean(a.compareDocumentPosition(b) & FOLLOWING);
      if (!follows(refresh, chevron)) return "refresh-not-before-chevron";
      return cluster.lastElementChild?.contains(chevron) ? "pyramid" : "chevron-not-last";
    });
    expect(order).toBe("pyramid");
  });

  /**
   * Proves: clicking `Refresh page` triggers a full browser reload
   * (`window.location.reload()`), discarding transient JS globals.
   *
   * Steps:
   * 1. Set `window.__refreshMarker = true`.
   * 2. Click `Refresh page` and wait for the `load` event.
   * 3. Assert `Refresh page` reappears and `window.__refreshMarker` is undefined.
   */
  test("clicking the refresh button reloads the page", async ({ page }) => {
    await page.evaluate(() => {
      (window as unknown as { __refreshMarker?: boolean }).__refreshMarker = true;
    });
    await Promise.all([page.waitForEvent("load"), refreshButton(page).click()]);
    await expect(refreshButton(page)).toBeVisible({ timeout: 10_000 });
    expect(
      await page.evaluate(
        () => (window as unknown as { __refreshMarker?: boolean }).__refreshMarker,
      ),
    ).toBeUndefined();
  });
});
